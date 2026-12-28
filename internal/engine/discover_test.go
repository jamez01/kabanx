package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kabanx/internal/store"
)

func TestScanWorkspaceReposAndPrompt(t *testing.T) {
	ws := t.TempDir()
	repoA := filepath.Join(ws, "repo-a")
	repoB := filepath.Join(ws, "group", "repo-b")
	for _, r := range []string{repoA, repoB} {
		if err := os.MkdirAll(filepath.Join(r, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	found := ScanWorkspaceRepos([]string{ws}, map[string]bool{repoA: true})
	if len(found) != 2 {
		t.Fatalf("expected 2 repos, got %d: %+v", len(found), found)
	}
	var sawA, sawB bool
	for _, r := range found {
		if r.Path == repoA && r.Registered {
			sawA = true
		}
		if r.Path == repoB && !r.Registered {
			sawB = true
		}
	}
	if !sawA || !sawB {
		t.Fatalf("unexpected registered flags: %+v", found)
	}

	cfg := store.DiscoveryConfig{
		WorkspaceDirs: []string{ws},
		DocsDirs:      []string{"/tmp/notes"},
		IncludeGitHub: true,
		IncludeClaude: true,
		Prompt:        "Prioritize urgent items from teammates first.",
		DefaultStatus: store.StatusTriage,
	}
	prompt := buildDiscoveryPrompt(cfg, nil, found, nil, []string{"/tmp/CLAUDE.md"}, true)
	if len(prompt) < 100 {
		t.Fatalf("prompt unexpectedly short: %s", prompt)
	}
}

func TestFindDueSyncsAndCatchUpOrdering(t *testing.T) {
	now := int64(100_000)
	cfg := store.SyncScheduleConfig{
		LocalSync:       store.SyncSchedule30m,
		QuickGitHubSync: store.SyncSchedule1h,
		FullGitHubSync:  store.SyncScheduleDaily,
		LastLocalRunAt:  now - 300,   // ran 5m ago -> not due
		LastQuickRunAt:  now - 10800, // ran 3h ago (ratio 3.0) -> overdue
		LastFullRunAt:   now - 90000, // ran 25h ago (ratio ~1.04) -> overdue
		CustomSyncs: []store.CustomSyncItem{
			{ID: "linear", Name: "Linear", Schedule: store.SyncSchedule2h, Prompt: "Check Linear MCP", LastRunAt: now - 14400}, // ratio 2.0
			{ID: "off", Name: "Disabled", Schedule: store.SyncScheduleOff, Prompt: "Skip me", LastRunAt: 0},
			{ID: "empty", Name: "Empty", Schedule: store.SyncSchedule30m, Prompt: "   ", LastRunAt: 0},
		},
	}

	due := FindDueSyncs(cfg, now)
	if len(due) != 3 {
		t.Fatalf("expected 3 due syncs, got %d: %+v", len(due), due)
	}
	if due[0].Key != "github" {
		t.Fatalf("expected most overdue sync 'github' first, got %q", due[0].Key)
	}
	if due[1].Key != "custom:linear" {
		t.Fatalf("expected second most overdue 'custom:linear', got %q", due[1].Key)
	}
	if due[2].Key != "full" {
		t.Fatalf("expected third most overdue 'full', got %q", due[2].Key)
	}
}

func TestFindDueSyncsNeverRunAreDue(t *testing.T) {
	cfg := store.DefaultSyncScheduleConfig()
	due := FindDueSyncs(cfg, 1_700_000_000)
	if len(due) != 3 {
		t.Fatalf("expected all 3 default syncs due on fresh install, got %d: %+v", len(due), due)
	}
}

func TestBuildCustomSyncPrompt(t *testing.T) {
	cfg := store.DefaultDiscoveryConfig()
	item := store.CustomSyncItem{
		ID:       "linear",
		Name:     "Linear MCP Sync",
		Schedule: store.SyncSchedule4h,
		Prompt:   "Query Linear MCP for assigned issues.",
	}
	prompt := buildCustomSyncPrompt(cfg, item, nil, nil)
	if !strings.Contains(prompt, "Linear MCP Sync") {
		t.Fatalf("expected prompt to include sync name")
	}
	if !strings.Contains(prompt, "Query Linear MCP for assigned issues.") {
		t.Fatalf("expected prompt to include custom instructions")
	}
}
