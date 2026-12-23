package engine

import "testing"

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
