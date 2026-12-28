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
	"sync"
	"time"

	"kabanx/internal/gitutil"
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

type linkedGitHubItem struct {
	Kind string // "pull" or "issues"
	URL  string
}

type ghItemStateFetcher func(ctx context.Context, kind, itemURL string) (string, error)

func parseGitHubItemURL(raw string) (kind, ownerRepo, number string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 4 && (parts[2] == "pull" || parts[2] == "issues") {
		if _, nErr := strconv.Atoi(parts[3]); nErr != nil {
			return "", "", "", false
		}
		return parts[2], parts[0] + "/" + parts[1], parts[3], true
	}
	return "", "", "", false
}

func parseGitHubPRURL(raw string) (ownerRepo string, ok bool) {
	kind, repo, _, valid := parseGitHubItemURL(raw)
	if !valid || kind != "pull" {
		return "", false
	}
	return repo, true
}

func extractLinkedGitHubItems(t store.Task) []linkedGitHubItem {
	var items []linkedGitHubItem
	seenKind := make(map[string]bool)

	addIfValid := func(raw string) {
		kind, ownerRepo, num, ok := parseGitHubItemURL(raw)
		if !ok || seenKind[kind] {
			return
		}
		seenKind[kind] = true
		items = append(items, linkedGitHubItem{
			Kind: kind,
			URL:  fmt.Sprintf("https://github.com/%s/%s/%s", ownerRepo, kind, num),
		})
	}

	if t.PRURL != nil && *t.PRURL != "" {
		addIfValid(*t.PRURL)
	}
	for _, field := range strings.Fields(t.Title + " " + t.Body) {
		cleaned := strings.TrimRight(strings.TrimLeft(field, "(<["), ").,;:]>'\"")
		if strings.HasPrefix(cleaned, "https://github.com/") || strings.HasPrefix(cleaned, "http://github.com/") {
			addIfValid(cleaned)
		}
	}
	return items
}

// PollGitHubOnce performs a lightweight, zero-LLM conditional poll against GitHub:
//  1. Checks /notifications with ETag / If-Modified-Since (304 costs zero rate limit).
//  2. Checks linked GitHub issues/PRs and auto-closes cards when closed/merged
//     (keeping PR cards open when they still have open follow-up child tasks).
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

	// Step A: Auto-sync open cards that have linked GitHub issues or PRs.
	closedCount := e.syncLinkedPRStatuses(ctx, ghPath)
	if closedCount > 0 {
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
		if closedCount > 0 {
			return true, fmt.Sprintf("GitHub auto-sync closed %d card(s); notifications unchanged", closedCount), nil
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
	fetch := func(ctx context.Context, kind, itemURL string) (string, error) {
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var cmd *exec.Cmd
		if kind == "issues" {
			cmd = exec.CommandContext(pctx, ghPath, "issue", "view", itemURL, "--json", "state,title")
		} else {
			cmd = exec.CommandContext(pctx, ghPath, "pr", "view", itemURL, "--json", "state,mergedAt,title")
		}
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		var info struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(out, &info); err != nil {
			return "", err
		}
		return strings.ToUpper(strings.TrimSpace(info.State)), nil
	}
	return e.syncLinkedGitHubStatuses(ctx, fetch)
}

func (e *Engine) hasTaskEventNote(taskID, note string) bool {
	detail, err := e.store.GetTaskDetail(taskID)
	if err != nil || detail == nil {
		return false
	}
	for _, ev := range detail.Events {
		if strings.Contains(ev.PayloadJSON, note) {
			return true
		}
	}
	return false
}

func (e *Engine) syncLinkedGitHubStatuses(ctx context.Context, fetch ghItemStateFetcher) int {
	tasks, err := e.store.ListTasks("", "")
	if err != nil {
		return 0
	}

	openChildren := make(map[string]int)
	for _, t := range tasks {
		if t.ParentID != nil && *t.ParentID != "" && t.Status != store.StatusDone && t.Status != store.StatusIgnored {
			openChildren[*t.ParentID]++
		}
	}

	type fetchJob struct {
		task store.Task
		item linkedGitHubItem
	}
	var jobs []fetchJob
	for _, t := range tasks {
		if t.Status == store.StatusDone || t.Status == store.StatusIgnored {
			continue
		}
		for _, item := range extractLinkedGitHubItems(t) {
			jobs = append(jobs, fetchJob{task: t, item: item})
		}
	}
	if len(jobs) == 0 {
		return 0
	}

	states := make([]string, len(jobs))
	const maxParallel = 4
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for i, job := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, j fetchJob) {
			defer wg.Done()
			defer func() { <-sem }()
			st, err := fetch(ctx, j.item.Kind, j.item.URL)
			if err == nil {
				states[idx] = strings.ToUpper(strings.TrimSpace(st))
			}
		}(i, job)
	}
	wg.Wait()

	closed := 0
	closedTask := make(map[string]bool)
	for i, job := range jobs {
		t := job.task
		item := job.item
		if closedTask[t.ID] {
			continue
		}
		state := states[i]
		if state == "" {
			continue
		}

		if item.Kind == "issues" && state == "CLOSED" {
			sum := fmt.Sprintf("Issue closed on GitHub (%s)", item.URL)
			if ok := e.completeTaskFromGitHub(t, sum); ok {
				closed++
				closedTask[t.ID] = true
				e.emit("board:updated")
				notify.Send("kabanx: Issue Closed", fmt.Sprintf("[%s] %s marked done", t.ProjectSlug, t.Title))
			}
			continue
		}

		if item.Kind == "pull" && (state == "MERGED" || state == "CLOSED") {
			verb := "closed"
			title := "kabanx: PR Closed"
			if state == "MERGED" {
				verb = "merged"
				title = "kabanx: PR Merged"
			}
			if followUps := openChildren[t.ID]; followUps > 0 {
				note := fmt.Sprintf("Linked PR %s on GitHub (%s); keeping card open due to %d open follow-up task(s)", verb, item.URL, followUps)
				if !e.hasTaskEventNote(t.ID, note) {
					_ = e.store.LogEvent(&t.ID, "updated", map[string]any{
						"note": note,
					})
				}
				continue
			}
			sum := fmt.Sprintf("PR %s on GitHub (%s)", verb, item.URL)
			if ok := e.completeTaskFromGitHub(t, sum); ok {
				closed++
				closedTask[t.ID] = true
				e.emit("board:updated")
				notify.Send(title, fmt.Sprintf("[%s] %s marked done", t.ProjectSlug, t.Title))
			}
		}
	}
	return closed
}

// completeTaskFromGitHub marks a task done only if its worktree (when present) has no
// uncommitted changes, removing the clean worktree and clearing worktree_path.
func (e *Engine) completeTaskFromGitHub(t store.Task, summary string) bool {
	in := store.UpdateTaskInput{
		Summary: &summary,
	}
	done := store.StatusDone
	in.Status = &done

	if t.WorktreePath != nil && *t.WorktreePath != "" {
		wtPath := *t.WorktreePath
		dirty, _, err := gitutil.HasUncommittedChanges(wtPath)
		if err != nil {
			return false
		}
		if dirty {
			note := fmt.Sprintf("Keeping card open because worktree %s has uncommitted changes", wtPath)
			if !e.hasTaskEventNote(t.ID, note) {
				_ = e.store.LogEvent(&t.ID, "updated", map[string]any{
					"note": note,
				})
			}
			return false
		}
		detail, err := e.store.GetTaskDetail(t.ID)
		if err != nil {
			return false
		}
		if err := gitutil.RemoveWorktree(detail.Project.RepoPath, wtPath); err != nil {
			return false
		}
		empty := ""
		in.WorktreePath = &empty
	}

	_, _, err := e.store.UpdateTask(t.ID, in)
	if err != nil {
		return false
	}
	e.StopTaskSessions(t.ID)
	return true
}
