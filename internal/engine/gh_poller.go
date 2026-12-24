package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"kabanx/internal/notify"
	"kabanx/internal/store"
)

type ghNotification struct {
	ID         string `json:"id"`
	Reason     string `json:"reason"`
	UpdatedAt  string `json:"updated_at"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Subject struct {
		Title string `json:"title"`
		Type  string `json:"type"`
		URL   string `json:"url"`
	} `json:"subject"`
}

// High-signal notification reasons that warrant waking the Quick GitHub Sync agent.
var highSignalReasons = map[string]bool{
	"assign":           true,
	"review_requested": true,
	"author":           true,
	"state_change":     true,
}

type httpResponseMeta struct {
	StatusCode   int
	ETag         string
	LastModified string
	PollInterval int
	Body         string
}

func parseHTTPHeadersAndBody(raw string) httpResponseMeta {
	meta := httpResponseMeta{}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	parts := strings.SplitN(normalized, "\n\n", 2)
	headerBlock := parts[0]
	if len(parts) == 2 {
		meta.Body = strings.TrimSpace(parts[1])
	}
	lines := strings.Split(headerBlock, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if i == 0 && strings.HasPrefix(line, "HTTP/") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				meta.StatusCode, _ = strconv.Atoi(fields[1])
			}
			continue
		}
		kv := strings.SplitN(line, ":", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		switch k {
		case "etag":
			meta.ETag = v
		case "last-modified":
			meta.LastModified = v
		case "x-poll-interval":
			meta.PollInterval, _ = strconv.Atoi(v)
		}
	}
	return meta
}

func parseGitHubPRURL(raw string) (ownerRepo string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 4 && parts[2] == "pull" {
		return parts[0] + "/" + parts[1], true
	}
	return "", false
}

// PollGitHubOnce performs a lightweight, zero-LLM conditional poll against GitHub:
//  1. Checks /notifications with ETag / If-Modified-Since (304 costs zero rate limit).
//  2. Checks linked pr_url cards and auto-closes any whose PR merged.
//  3. Triggers Quick GitHub Sync only when high-signal deltas newer than LastWatermarkAt arrive.
func (e *Engine) PollGitHubOnce(ctx context.Context) (changed bool, summary string, err error) {
	cfg, cfgErr := e.store.GetDiscoveryConfig()
	if cfgErr != nil || !cfg.IncludeGitHub {
		return false, "github polling disabled", nil
	}
	ghPath, lookErr := exec.LookPath("gh")
	if lookErr != nil || ghPath == "" {
		return false, "gh CLI not found", nil
	}

	syncState, _ := e.store.GetGitHubSyncState()
	now := time.Now().Unix()

	// Step A: Auto-sync open cards that have a linked GitHub PR URL.
	mergedCount := e.syncLinkedPRStatuses(ctx, ghPath)
	if mergedCount > 0 {
		changed = true
	}

	// Step B: Conditional /notifications check using ETag / Last-Modified.
	args := []string{"api", "-i", "/notifications?all=false"}
	if syncState.NotificationsETag != "" {
		args = append(args, "-H", "If-None-Match: "+syncState.NotificationsETag)
	} else if syncState.LastModified != "" {
		args = append(args, "-H", "If-Modified-Since: "+syncState.LastModified)
	}

	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, ghPath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	meta := parseHTTPHeadersAndBody(stdout.String())
	if meta.PollInterval > 0 {
		syncState.PollIntervalSec = meta.PollInterval
	}
	syncState.LastCheckedAt = now

	// `gh api -i` returns non-zero on 304 in some versions, so inspect status code first.
	if meta.StatusCode == 304 || strings.Contains(stderr.String(), "304") {
		syncState.LastStatus = "304 Not Modified (no changes)"
		_ = e.store.SaveGitHubSyncState(syncState)
		if mergedCount > 0 {
			return true, fmt.Sprintf("PR auto-sync closed %d merged card(s); notifications unchanged", mergedCount), nil
		}
		return false, syncState.LastStatus, nil
	}
	if runErr != nil {
		msg := lastNonEmptyLine(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		syncState.LastStatus = "error: " + msg
		_ = e.store.SaveGitHubSyncState(syncState)
		return changed, syncState.LastStatus, fmt.Errorf("gh poll: %s", msg)
	}

	if meta.ETag != "" {
		syncState.NotificationsETag = meta.ETag
	}
	if meta.LastModified != "" {
		syncState.LastModified = meta.LastModified
	}

	var notes []ghNotification
	if err := json.Unmarshal([]byte(meta.Body), &notes); err != nil {
		syncState.LastStatus = "200 OK (could not parse notifications)"
		_ = e.store.SaveGitHubSyncState(syncState)
		return changed, syncState.LastStatus, nil
	}

	prevWatermark := syncState.LastWatermarkAt
	newest := prevWatermark
	var deltaTitles []string

	for _, n := range notes {
		ts := int64(0)
		if t, pErr := time.Parse(time.RFC3339, n.UpdatedAt); pErr == nil {
			ts = t.Unix()
		}
		if ts > newest {
			newest = ts
		}
		if !highSignalReasons[n.Reason] {
			continue
		}
		// On very first baseline poll, record watermark without waking Claude immediately.
		if prevWatermark > 0 && ts > prevWatermark {
			deltaTitles = append(deltaTitles, fmt.Sprintf("%s: %s (%s)", n.Repository.FullName, n.Subject.Title, n.Reason))
		}
	}
	syncState.LastWatermarkAt = newest

	if len(deltaTitles) > 0 {
		changed = true
		syncState.LastStatus = fmt.Sprintf("%d new GitHub update(s)", len(deltaTitles))
		_ = e.store.SaveGitHubSyncState(syncState)
		_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
			"decision": "github_delta",
			"reason":   fmt.Sprintf("Detected %d new GitHub update(s): %s", len(deltaTitles), strings.Join(deltaTitles, "; ")),
		})
		e.emit("board:updated")
		// Wake incremental Quick GitHub Sync only if not already running.
		if !e.GetDiscoveryStatus().Running {
			_ = e.StartQuickGitHubSync(ctx)
		}
		return true, syncState.LastStatus, nil
	}

	if prevWatermark == 0 {
		syncState.LastStatus = fmt.Sprintf("Baseline watermark set (%d notifications)", len(notes))
	} else {
		syncState.LastStatus = "No new high-signal GitHub updates"
	}
	_ = e.store.SaveGitHubSyncState(syncState)
	return changed, syncState.LastStatus, nil
}

func (e *Engine) syncLinkedPRStatuses(ctx context.Context, ghPath string) int {
	tasks, err := e.store.ListTasks("", "")
	if err != nil {
		return 0
	}
	merged := 0
	for _, t := range tasks {
		if t.Status == store.StatusDone || t.PRURL == nil || *t.PRURL == "" {
			continue
		}
		prURL := *t.PRURL
		if _, ok := parseGitHubPRURL(prURL); !ok {
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(pctx, ghPath, "pr", "view", prURL, "--json", "state,mergedAt,title")
		out, err := cmd.Output()
		cancel()
		if err != nil {
			continue
		}
		var info struct {
			State    string `json:"state"`
			MergedAt string `json:"mergedAt"`
			Title    string `json:"title"`
		}
		if err := json.Unmarshal(out, &info); err != nil {
			continue
		}
		switch strings.ToUpper(info.State) {
		case "MERGED":
			done := store.StatusDone
			sum := fmt.Sprintf("PR merged on GitHub (%s)", prURL)
			if _, _, err := e.store.UpdateTask(t.ID, store.UpdateTaskInput{
				Status:  &done,
				Summary: &sum,
			}); err == nil {
				merged++
				e.emit("board:updated")
				notify.Send("kabanx: PR Merged", fmt.Sprintf("[%s] %s marked done", t.ProjectSlug, t.Title))
			}
		case "CLOSED":
			_ = e.store.LogEvent(&t.ID, "updated", map[string]any{
				"note": fmt.Sprintf("Linked PR closed without merge: %s", prURL),
			})
		}
	}
	return merged
}
