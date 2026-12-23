package engine

import (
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
	Number         int    `json:"number"`
	Title          string `json:"title"`
	URL            string `json:"url"`
	UpdatedAt      string `json:"updatedAt"`
	ReviewDecision string `json:"reviewDecision,omitempty"`
	Author         struct {
		Login string `json:"login"`
	} `json:"author"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	Kind   string `json:"kind"`   // "issue" or "pr"
	Reason string `json:"reason"` // "assigned", "review_requested", "authored_unassigned"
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
	seen := make(map[string]bool)
	out := make([]ghSearchItem, 0, len(items))
	for _, it := range items {
		u := strings.TrimRight(strings.TrimSpace(it.URL), ".,;:")
		if u == "" || seen[u] || trackedURLs[u] {
			continue
		}
		switch it.Reason {
		case "assigned":
			if !isLoginInAssignees(it, login) {
				continue
			}
		case "review_requested":
			// Only include PR review requests where the PR is not explicitly assigned to someone else
			// (Wait: if review is explicitly requested from @me, always include it.)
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

// fetchOwnedGitHubItems runs narrow, single-command gh search queries and returns
// a hard-filtered list of open issues/PRs belonging strictly to login.
func fetchOwnedGitHubItems(ctx context.Context, ghPath, login string, trackedURLs map[string]bool) []ghSearchItem {
	if ghPath == "" || login == "" {
		return nil
	}
	queries := []struct {
		kind   string
		reason string
		args   []string
	}{
		{
			kind: "issue", reason: "assigned",
			args: []string{"search", "issues", "--assignee", "@me", "--state", "open", "--limit", "50", "--json", "repository,number,title,url,author,assignees,updatedAt"},
		},
		{
			kind: "pr", reason: "assigned",
			args: []string{"search", "prs", "--assignee", "@me", "--state", "open", "--limit", "30", "--json", "repository,number,title,url,author,assignees,reviewDecision,updatedAt"},
		},
		{
			kind: "pr", reason: "review_requested",
			args: []string{"search", "prs", "--review-requested", "@me", "--state", "open", "--limit", "20", "--json", "repository,number,title,url,author,assignees,reviewDecision,updatedAt"},
		},
		{
			kind: "pr", reason: "authored_unassigned",
			args: []string{"search", "prs", "--author", "@me", "--state", "open", "--limit", "30", "--json", "repository,number,title,url,author,assignees,reviewDecision,updatedAt"},
		},
	}

	var all []ghSearchItem
	for _, q := range queries {
		qctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		cmd := exec.CommandContext(qctx, ghPath, q.args...)
		out, err := cmd.Output()
		cancel()
		if err != nil {
			continue
		}
		var batch []ghSearchItem
		if err := json.Unmarshal(out, &batch); err != nil {
			continue
		}
		for i := range batch {
			batch[i].Kind = q.kind
			batch[i].Reason = q.reason
		}
		all = append(all, batch...)
	}
	return filterOwnedGitHubItems(all, login, trackedURLs)
}

func formatOwnedGitHubSection(items []ghSearchItem) string {
	if len(items) == 0 {
		return "## Pre-Filtered GitHub Issues & PRs Owned by User\nNone new (all open assigned/review-requested/authored items are either empty or already tracked on the board). Do NOT search GitHub for other items.\n\n"
	}
	raw, _ := json.MarshalIndent(items, "", "  ")
	return fmt.Sprintf("## Pre-Filtered GitHub Issues & PRs Owned by User (%d new)\nThese were already hard-filtered in Go to ONLY items assigned to the user, review-requested from the user, or authored by the user and unassigned (and not already on the board). Create cards ONLY from this list (do NOT pull other people's items):\n%s\n\n", len(items), string(raw))
}
