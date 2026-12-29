package engine

import (
	"context"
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

func TestExtractTrackedURLs(t *testing.T) {
	prURL := "https://github.com/Blueleaf/repo/pull/1"
	summary := "Related to https://github.com/Blueleaf/repo/pull/2."
	blocked := "After merging (https://github.com/Blueleaf/repo/pull/3), review https://github.com/Blueleaf/repo/issues/4"
	tasks := []store.Task{
		{
			Title:         "Track https://github.com/Blueleaf/repo/pull/5",
			Body:          "Source: https://github.com/Blueleaf/repo/pull/6",
			PRURL:         &prURL,
			Summary:       &summary,
			BlockedReason: &blocked,
		},
	}

	direct, all := extractTrackedURLs(tasks)
	for _, u := range []string{
		"https://github.com/Blueleaf/repo/pull/1",
		"https://github.com/Blueleaf/repo/pull/5",
		"https://github.com/Blueleaf/repo/pull/6",
	} {
		if !direct[u] || !all[u] {
			t.Fatalf("expected %s in both direct and all, direct=%v all=%v", u, direct[u], all[u])
		}
	}
	for _, u := range []string{
		"https://github.com/Blueleaf/repo/pull/2",
		"https://github.com/Blueleaf/repo/pull/3",
		"https://github.com/Blueleaf/repo/issues/4",
	} {
		if direct[u] {
			t.Fatalf("did not expect indirect mention %s in direct", u)
		}
		if !all[u] {
			t.Fatalf("expected indirect mention %s in all", u)
		}
	}
}

func TestBuildDiscoveryPromptNoReviewDecision(t *testing.T) {
	cfg := store.DefaultDiscoveryConfig()
	cfg.IncludeGitHub = true
	prompt := buildDiscoveryPrompt(cfg, nil, nil, nil, nil, true, "jamez01")
	if strings.Contains(prompt, "reviewDecision") {
		t.Fatalf("prompt must not reference reviewDecision:\n%s", prompt)
	}
	if strings.Contains(prompt, "gh search prs --assignee") {
		t.Fatalf("prompt must not instruct gh search prs --assignee:\n%s", prompt)
	}
	if !strings.Contains(prompt, "team-review-requested:") {
		t.Fatalf("prompt should include team-review-requested guidance")
	}
	if !strings.Contains(prompt, "--author @me --state open --limit 100") {
		t.Fatalf("prompt should use --limit 100 for authored PRs")
	}
}

func TestRunDiscoveryPreservesIncludeGitHub(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kabanx.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	cfg := store.DefaultDiscoveryConfig()
	cfg.IncludeGitHub = true
	cfg.IncludeClaude = false
	cfg.WorkspaceDirs = nil
	cfg.DocsDirs = nil
	if err := s.SaveDiscoveryConfig(cfg); err != nil {
		t.Fatalf("save cfg: %v", err)
	}

	eng := New(s, dbPath, 1, nil)
	localCfg := cfg
	localCfg.IncludeGitHub = false // per-run override used by StartLocalSync
	ctx, cancel := context.WithCancel(context.Background())
	logPath := filepath.Join(dir, "discover-local.log")
	eng.wg.Add(1)
	eng.runDiscovery(ctx, cancel, "", localCfg, "local", nil, logPath)

	after, err := s.GetDiscoveryConfig()
	if err != nil {
		t.Fatalf("get cfg: %v", err)
	}
	if !after.IncludeGitHub {
		t.Fatalf("expected local sync not to disable stored IncludeGitHub")
	}
	if after.LastRunAt == 0 {
		t.Fatalf("expected LastRunAt to be updated after sync finished")
	}
}
