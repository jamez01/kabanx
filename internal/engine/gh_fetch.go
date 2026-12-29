package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type ghSearchItem struct {
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	UpdatedAt string `json:"updatedAt"`
	Author    struct {
		Login string `json:"login"`
	} `json:"author"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	Kind   string `json:"kind"`   // "issue" or "pr"
	Reason string `json:"reason"` // "assigned", "review_requested", "authored_unassigned"
}

type ghRunner func(ctx context.Context, ghPath string, args ...string) ([]byte, error)

func defaultGHRunner(ctx context.Context, ghPath string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, ghPath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText != "" {
			return stdout.Bytes(), fmt.Errorf("%w: %s", err, errText)
		}
		return stdout.Bytes(), err
	}
	return stdout.Bytes(), nil
}

const maxAuthoredPRAge = 90 * 24 * time.Hour

func isStaleAuthoredPR(it ghSearchItem, now time.Time) bool {
	if !strings.EqualFold(it.Kind, "pr") || it.Reason != "authored_unassigned" {
		return false
	}
	raw := strings.TrimSpace(it.UpdatedAt)
	if raw == "" {
		return false
	}
	updated, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return false
	}
	return now.Sub(updated) > maxAuthoredPRAge
}

func isSnykPR(it ghSearchItem) bool {
	if !strings.EqualFold(it.Kind, "pr") && it.Kind != "" {
		return false
	}
	if strings.EqualFold(it.Author.Login, "snyk-bot") {
		return true
	}
	title := strings.ToLower(strings.TrimSpace(it.Title))
	return strings.Contains(title, "[snyk]")
}

func isLoginInAssignees(item ghSearchItem, login string) bool {
	if login == "" {
		return false
	}
	for _, a := range item.Assignees {
		if strings.EqualFold(a.Login, login) {
			return true
		}
	}
	return false
}

// filterOwnedGitHubItems enforces strict ownership in Go before Claude ever sees
// any GitHub issue or PR.
func filterOwnedGitHubItems(items []ghSearchItem, login string, trackedURLs map[string]bool) []ghSearchItem {
	return filterOwnedGitHubItemsWithTracked(items, login, trackedURLs, trackedURLs)
}

func filterOwnedGitHubItemsWithTracked(items []ghSearchItem, login string, directTrackedURLs, allTrackedURLs map[string]bool) []ghSearchItem {
	return filterOwnedGitHubItemsAt(items, login, directTrackedURLs, allTrackedURLs, time.Now())
}

func filterOwnedGitHubItemsAt(items []ghSearchItem, login string, directTrackedURLs, allTrackedURLs map[string]bool, now time.Time) []ghSearchItem {
	seen := make(map[string]bool)
	out := make([]ghSearchItem, 0, len(items))
	for _, it := range items {
		u := strings.TrimRight(strings.TrimSpace(it.URL), ".,;:")
		if u == "" || seen[u] {
			continue
		}
		if isSnykPR(it) || isStaleAuthoredPR(it, now) {
			continue
		}
		// For PRs (authored or review-requested), only count a PR as tracked when
		// directly linked in a card's title, body, or pr_url — not passing mentions
		// in summary or blocked_reason.
		if strings.EqualFold(it.Kind, "pr") {
			if directTrackedURLs[u] {
				continue
			}
		} else if allTrackedURLs[u] {
			continue
		}
		switch it.Reason {
		case "assigned":
			if !isLoginInAssignees(it, login) {
				continue
			}
		case "review_requested":
			// Always include PRs where review is explicitly requested from @me or one of @me's teams.
		case "authored_unassigned":
			// Only include authored PRs/issues if authored by @me AND either unassigned or assigned to @me
			if !strings.EqualFold(it.Author.Login, login) {
				continue
			}
			if len(it.Assignees) > 0 && !isLoginInAssignees(it, login) {
				continue
			}
		default:
			continue
		}
		it.URL = u
		seen[u] = true
		out = append(out, it)
	}
	return out
}

func fetchUserTeamsWithRunner(ctx context.Context, ghPath string, runner ghRunner) ([]string, error) {
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := runner(tctx, ghPath, "api", "user/teams", "--jq", `.[] | "\(.organization.login)/\(.slug)"`)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var teams []string
	for _, line := range strings.Split(string(out), "\n") {
		team := strings.TrimSpace(line)
		if team == "" || !strings.Contains(team, "/") || seen[team] {
			continue
		}
		seen[team] = true
		teams = append(teams, team)
	}
	return teams, nil
}

// fetchOwnedGitHubItems runs narrow, single-command gh search queries and returns
// a hard-filtered list of open issues/PRs belonging strictly to login, along with
// any query errors (including stderr) that occurred.
func fetchOwnedGitHubItems(ctx context.Context, ghPath, login string, directTrackedURLs, allTrackedURLs map[string]bool) ([]ghSearchItem, []string) {
	return fetchOwnedGitHubItemsWithRunner(ctx, ghPath, login, directTrackedURLs, allTrackedURLs, defaultGHRunner)
}

func fetchOwnedGitHubItemsWithRunner(ctx context.Context, ghPath, login string, directTrackedURLs, allTrackedURLs map[string]bool, runner ghRunner) ([]ghSearchItem, []string) {
	if ghPath == "" || login == "" {
		return nil, nil
	}
	if runner == nil {
		runner = defaultGHRunner
	}

	type ghQuery struct {
		label  string
		kind   string
		reason string
		args   []string
	}
	queries := []ghQuery{
		{
			label: "issues assigned to @me",
			kind:  "issue", reason: "assigned",
			args: []string{"search", "issues", "--assignee", "@me", "--state", "open", "--limit", "50", "--json", "repository,number,title,url,author,assignees,updatedAt"},
		},
		{
			label: "prs review-requested from @me",
			kind:  "pr", reason: "review_requested",
			args: []string{"search", "prs", "--review-requested", "@me", "--state", "open", "--limit", "30", "--json", "repository,number,title,url,author,assignees,updatedAt"},
		},
		{
			label: "prs authored by @me",
			kind:  "pr", reason: "authored_unassigned",
			args: []string{"search", "prs", "--author", "@me", "--state", "open", "--limit", "100", "--json", "repository,number,title,url,author,assignees,updatedAt"},
		},
	}

	var errs []string
	teams, teamErr := fetchUserTeamsWithRunner(ctx, ghPath, runner)
	if teamErr != nil {
		errs = append(errs, fmt.Sprintf("user/teams: %v", teamErr))
	} else {
		for _, team := range teams {
			queries = append(queries, ghQuery{
				label: fmt.Sprintf("prs team-review-requested:%s", team),
				kind:  "pr", reason: "review_requested",
				args: []string{"search", "prs", "team-review-requested:" + team, "--state", "open", "--limit", "30", "--json", "repository,number,title,url,author,assignees,updatedAt"},
			})
		}
	}

	var all []ghSearchItem
	for _, q := range queries {
		qctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		out, err := runner(qctx, ghPath, q.args...)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", q.label, err))
			continue
		}
		var batch []ghSearchItem
		if err := json.Unmarshal(out, &batch); err != nil {
			errs = append(errs, fmt.Sprintf("%s: invalid JSON: %v", q.label, err))
			continue
		}
		for i := range batch {
			batch[i].Kind = q.kind
			batch[i].Reason = q.reason
		}
		all = append(all, batch...)
	}
	return filterOwnedGitHubItemsWithTracked(all, login, directTrackedURLs, allTrackedURLs), errs
}

func formatOwnedGitHubSection(items []ghSearchItem) string {
	if len(items) == 0 {
		return "## Pre-Filtered GitHub Issues & PRs Owned by User\nNone new (all open assigned/review-requested/authored items are either empty or already tracked on the board). Do NOT search GitHub for other items.\n\n"
	}
	raw, _ := json.MarshalIndent(items, "", "  ")
	return fmt.Sprintf("## Pre-Filtered GitHub Issues & PRs Owned by User (%d new)\nThese were already hard-filtered in Go to ONLY items assigned to the user (issues), review-requested from the user or their teams (PRs), or authored by the user and unassigned (PRs), excluding Snyk PRs and items already on the board. Create cards ONLY from this list (do NOT pull other people's items):\n%s\n\n", len(items), string(raw))
}
