package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFilterOwnedGitHubItems(t *testing.T) {
	tracked := map[string]bool{
		"https://github.com/org/repo/pull/10": true,
	}
	items := []ghSearchItem{
		// Already tracked -> must drop
		{URL: "https://github.com/org/repo/pull/10", Kind: "pr", Reason: "assigned",
			Assignees: []struct{ Login string `json:"login"` }{{Login: "jamez01"}}},
		// Assigned to someone else -> must drop
		{URL: "https://github.com/org/repo/issues/11", Kind: "issue", Reason: "assigned",
			Assignees: []struct{ Login string `json:"login"` }{{Login: "other-dev"}}},
		// Assigned to me -> must keep
		{URL: "https://github.com/org/repo/issues/12", Kind: "issue", Reason: "assigned",
			Assignees: []struct{ Login string `json:"login"` }{{Login: "jamez01"}}},
		// Authored by me but assigned to someone else -> must drop
		{URL: "https://github.com/org/repo/pull/13", Kind: "pr", Reason: "authored_unassigned",
			Author:    struct{ Login string `json:"login"` }{Login: "jamez01"},
			Assignees: []struct{ Login string `json:"login"` }{{Login: "other-dev"}}},
		// Authored by me and unassigned -> must keep
		{URL: "https://github.com/org/repo/pull/14", Kind: "pr", Reason: "authored_unassigned",
			Author: struct{ Login string `json:"login"` }{Login: "jamez01"}},
		// Review requested from me -> must keep
		{URL: "https://github.com/org/repo/pull/15", Kind: "pr", Reason: "review_requested"},
	}

	got := filterOwnedGitHubItems(items, "jamez01", tracked)
	if len(got) != 3 {
		t.Fatalf("expected 3 owned untracked items, got %d: %+v", len(got), got)
	}
	want := map[string]bool{
		"https://github.com/org/repo/issues/12": true,
		"https://github.com/org/repo/pull/14":   true,
		"https://github.com/org/repo/pull/15":   true,
	}
	for _, it := range got {
		if !want[it.URL] {
			t.Fatalf("unexpected item kept: %+v", it)
		}
	}
}

func TestFilterOwnedGitHubItemsSkipsStaleAuthoredPRs(t *testing.T) {
	now := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
	items := []ghSearchItem{
		// Recent authored PR (26 days old) -> keep
		{URL: "https://github.com/Blueleaf/repo/pull/1", Kind: "pr", Reason: "authored_unassigned",
			UpdatedAt: "2026-12-02T12:00:00Z", Author: struct{ Login string `json:"login"` }{Login: "jamez01"}},
		// Stale authored PR (132 days old) -> drop
		{URL: "https://github.com/Blueleaf/repo/pull/2", Kind: "pr", Reason: "authored_unassigned",
			UpdatedAt: "2026-08-18T12:00:00Z", Author: struct{ Login string `json:"login"` }{Login: "jamez01"}},
		// Very old external authored PR -> drop
		{URL: "https://github.com/engineyard/core-client-rb/pull/105", Kind: "pr", Reason: "authored_unassigned",
			UpdatedAt: "2018-05-16T00:00:00Z", Author: struct{ Login string `json:"login"` }{Login: "jamez01"}},
		// Old review-requested PR -> keep (explicit review request)
		{URL: "https://github.com/Blueleaf/repo/pull/3", Kind: "pr", Reason: "review_requested",
			UpdatedAt: "2026-06-01T00:00:00Z", Author: struct{ Login string `json:"login"` }{Login: "other-dev"}},
	}

	got := filterOwnedGitHubItemsAt(items, "jamez01", nil, nil, now)
	want := map[string]bool{
		"https://github.com/Blueleaf/repo/pull/1": true,
		"https://github.com/Blueleaf/repo/pull/3": true,
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d items, got %d: %+v", len(want), len(got), got)
	}
	for _, it := range got {
		if !want[it.URL] {
			t.Fatalf("unexpected item kept: %+v", it)
		}
	}
}

func TestFilterOwnedGitHubItemsSnykAndTrackedScoping(t *testing.T) {
	direct := map[string]bool{
		"https://github.com/Blueleaf/repo/pull/1": true,
	}
	all := map[string]bool{
		"https://github.com/Blueleaf/repo/pull/1":   true,
		"https://github.com/Blueleaf/repo/pull/2":   true, // only in blocked_reason/summary
		"https://github.com/Blueleaf/repo/pull/3":   true, // authored, only in blocked_reason/summary
		"https://github.com/Blueleaf/repo/issues/4": true, // issue in summary/blocked_reason
	}
	items := []ghSearchItem{
		// Snyk PR by title -> drop
		{URL: "https://github.com/Blueleaf/repo/pull/10", Kind: "pr", Reason: "authored_unassigned",
			Title: "[Snyk] Fix for 4 vulnerabilities", Author: struct{ Login string `json:"login"` }{Login: "jamez01"}},
		// Snyk PR by author -> drop
		{URL: "https://github.com/Blueleaf/repo/pull/11", Kind: "pr", Reason: "review_requested",
			Title: "Upgrade deps", Author: struct{ Login string `json:"login"` }{Login: "snyk-bot"}},
		// Legitimate PR mentioning snyk -> keep
		{URL: "https://github.com/Blueleaf/repo/pull/12", Kind: "pr", Reason: "authored_unassigned",
			Title: "chore: add snyk check to CI", Author: struct{ Login string `json:"login"` }{Login: "jamez01"}},
		// Directly tracked PR -> drop
		{URL: "https://github.com/Blueleaf/repo/pull/1", Kind: "pr", Reason: "review_requested"},
		// Review-requested PR only in blocked_reason/summary -> keep
		{URL: "https://github.com/Blueleaf/repo/pull/2", Kind: "pr", Reason: "review_requested"},
		// Authored PR only in blocked_reason/summary -> keep
		{URL: "https://github.com/Blueleaf/repo/pull/3", Kind: "pr", Reason: "authored_unassigned",
			Author: struct{ Login string `json:"login"` }{Login: "jamez01"}},
		// Issue in allTracked -> drop
		{URL: "https://github.com/Blueleaf/repo/issues/4", Kind: "issue", Reason: "assigned",
			Assignees: []struct{ Login string `json:"login"` }{{Login: "jamez01"}}},
	}

	got := filterOwnedGitHubItemsWithTracked(items, "jamez01", direct, all)
	want := map[string]bool{
		"https://github.com/Blueleaf/repo/pull/12": true,
		"https://github.com/Blueleaf/repo/pull/2":  true,
		"https://github.com/Blueleaf/repo/pull/3":  true,
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d items, got %d: %+v", len(want), len(got), got)
	}
	for _, it := range got {
		if !want[it.URL] {
			t.Fatalf("unexpected item kept: %+v", it)
		}
	}
}

func TestFetchOwnedGitHubItemsQueryArgsAndTeams(t *testing.T) {
	var seenArgs [][]string
	runner := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		cp := append([]string(nil), args...)
		seenArgs = append(seenArgs, cp)
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "reviewDecision") {
			t.Fatalf("query must not request reviewDecision: %s", joined)
		}
		if strings.Contains(joined, "search prs --assignee") {
			t.Fatalf("PR query must not use --assignee: %s", joined)
		}
		switch {
		case args[0] == "api" && args[1] == "user/teams":
			return []byte("Blueleaf/sre-team\nBlueleaf/sre-team\n\n"), nil
		case strings.Contains(joined, "search issues --assignee @me"):
			return []byte(`[]`), nil
		case strings.Contains(joined, "search prs --review-requested @me"):
			return []byte(`[{"repository":{"nameWithOwner":"Blueleaf/bl-platform-api"},"number":14,"title":"Setup","url":"https://github.com/Blueleaf/bl-platform-api/pull/14","author":{"login":"nqtien310"},"assignees":[],"updatedAt":"2026-12-28T16:00:00Z"}]`), nil
		case strings.Contains(joined, "team-review-requested:Blueleaf/sre-team"):
			return []byte(`[{"repository":{"nameWithOwner":"Blueleaf/bl-sre-aws-ecr"},"number":15,"title":"Add ECR","url":"https://github.com/Blueleaf/bl-sre-aws-ecr/pull/15","author":{"login":"jamez01"},"assignees":[],"updatedAt":"2026-12-28T15:00:00Z"}]`), nil
		case strings.Contains(joined, "search prs --author @me"):
			if !strings.Contains(joined, "--limit 100") {
				t.Fatalf("expected authored PR query to use --limit 100, got: %s", joined)
			}
			return []byte(`[{"repository":{"nameWithOwner":"Blueleaf/foo"},"number":99,"title":"[Snyk] Fix vuln","url":"https://github.com/Blueleaf/foo/pull/99","author":{"login":"jamez01"},"assignees":[],"updatedAt":"2026-01-01T00:00:00Z"}]`), nil
		default:
			t.Fatalf("unexpected gh args: %v", args)
			return nil, nil
		}
	}

	items, errs := fetchOwnedGitHubItemsWithRunner(context.Background(), "gh", "jamez01", nil, nil, runner)
	if len(errs) != 0 {
		t.Fatalf("expected no errors, got %v", errs)
	}
	if len(seenArgs) != 5 {
		t.Fatalf("expected 5 gh calls (teams + 1 issue + 3 pr), got %d: %v", len(seenArgs), seenArgs)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 non-Snyk PRs, got %d: %+v", len(items), items)
	}
	want := map[string]bool{
		"https://github.com/Blueleaf/bl-platform-api/pull/14": true,
		"https://github.com/Blueleaf/bl-sre-aws-ecr/pull/15":  true,
	}
	for _, it := range items {
		if !want[it.URL] {
			t.Fatalf("unexpected item returned: %+v", it)
		}
	}
}

func TestFetchOwnedGitHubItemsReportsErrors(t *testing.T) {
	runner := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case args[0] == "api" && args[1] == "user/teams":
			return nil, errors.New("exit status 1: HTTP 403 missing read:org")
		case strings.Contains(joined, "search issues --assignee @me"):
			return []byte(`{not valid json`), nil
		case strings.Contains(joined, "search prs --review-requested @me"):
			return nil, errors.New(`exit status 1: Unknown JSON field: "reviewDecision"`)
		case strings.Contains(joined, "search prs --author @me"):
			return []byte(`[{"repository":{"nameWithOwner":"Blueleaf/bl-sre-aws-ecr"},"number":15,"title":"Add ECR","url":"https://github.com/Blueleaf/bl-sre-aws-ecr/pull/15","author":{"login":"jamez01"},"assignees":[],"updatedAt":"2026-12-28T15:00:00Z"}]`), nil
		default:
			return []byte(`[]`), nil
		}
	}

	items, errs := fetchOwnedGitHubItemsWithRunner(context.Background(), "gh", "jamez01", nil, nil, runner)
	if len(errs) != 3 {
		t.Fatalf("expected 3 errors, got %d: %v", len(errs), errs)
	}
	joinedErrs := strings.Join(errs, "\n")
	for _, wantSub := range []string{"read:org", "invalid JSON", "reviewDecision"} {
		if !strings.Contains(joinedErrs, wantSub) {
			t.Fatalf("expected errors to include %q, got:\n%s", wantSub, joinedErrs)
		}
	}
	if len(items) != 1 || items[0].Number != 15 {
		t.Fatalf("expected surviving query item #15, got %+v", items)
	}
}
