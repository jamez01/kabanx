package engine

import (
	"os"
	"path/filepath"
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
