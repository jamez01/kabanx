package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSyncScheduleConfigDefaultsAndPersistence(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	def, err := s.GetSyncScheduleConfig()
	if err != nil {
		t.Fatalf("get default sync config: %v", err)
	}
	if def.LocalSync != SyncSchedule30m {
		t.Fatalf("expected default local_sync=30m, got %q", def.LocalSync)
	}
	if def.QuickGitHubSync != SyncSchedule1h {
		t.Fatalf("expected default quick_github_sync=1h, got %q", def.QuickGitHubSync)
	}
	if def.FullGitHubSync != SyncScheduleDaily {
		t.Fatalf("expected default full_github_sync=daily, got %q", def.FullGitHubSync)
	}
	if len(def.CustomSyncs) != 0 {
		t.Fatalf("expected empty default custom_syncs, got %d", len(def.CustomSyncs))
	}

	// Verify all valid dropdown durations.
	cases := map[string]time.Duration{
		SyncSchedule30m:   30 * time.Minute,
		SyncSchedule1h:    time.Hour,
		SyncSchedule2h:    2 * time.Hour,
		SyncSchedule4h:    4 * time.Hour,
		SyncScheduleDaily: 24 * time.Hour,
	}
	for mode, want := range cases {
		got, ok := SyncIntervalDuration(mode)
		if !ok || got != want {
			t.Fatalf("SyncIntervalDuration(%q) = (%v, %v), want (%v, true)", mode, got, ok, want)
		}
	}
	if _, ok := SyncIntervalDuration(SyncScheduleOff); ok {
		t.Fatalf("expected SyncScheduleOff to return ok=false")
	}

	cfg := SyncScheduleConfig{
		LocalSync:       SyncSchedule2h,
		QuickGitHubSync: "invalid",
		FullGitHubSync:  SyncScheduleOff,
		CustomSyncs: []CustomSyncItem{
			{ID: "linear", Name: "Linear MCP", Schedule: SyncSchedule4h, Prompt: "Sync Linear issues"},
			{ID: "bad", Name: "Bad Schedule", Schedule: "bogus", Prompt: "Check MCP"},
			{ID: "linear", Name: "Duplicate", Schedule: SyncSchedule1h, Prompt: "Dup"},
		},
	}
	if err := s.SaveSyncScheduleConfig(cfg); err != nil {
		t.Fatalf("save sync config: %v", err)
	}

	loaded, err := s.GetSyncScheduleConfig()
	if err != nil {
		t.Fatalf("get saved sync config: %v", err)
	}
	if loaded.LocalSync != SyncSchedule2h {
		t.Fatalf("expected local_sync=2h, got %q", loaded.LocalSync)
	}
	if loaded.QuickGitHubSync != SyncSchedule1h {
		t.Fatalf("expected invalid quick_github_sync normalized to default 1h, got %q", loaded.QuickGitHubSync)
	}
	if loaded.FullGitHubSync != SyncScheduleOff {
		t.Fatalf("expected full_github_sync=off, got %q", loaded.FullGitHubSync)
	}
	if len(loaded.CustomSyncs) != 2 {
		t.Fatalf("expected 2 deduplicated custom syncs, got %d", len(loaded.CustomSyncs))
	}
	if loaded.CustomSyncs[1].Schedule != SyncScheduleOff {
		t.Fatalf("expected invalid custom schedule normalized to off, got %q", loaded.CustomSyncs[1].Schedule)
	}

	if err := s.MarkSyncCompleted("local", "", 1000); err != nil {
		t.Fatalf("MarkSyncCompleted local: %v", err)
	}
	if err := s.MarkSyncCompleted("github", "", 2000); err != nil {
		t.Fatalf("MarkSyncCompleted github: %v", err)
	}
	if err := s.MarkSyncCompleted("full", "", 3000); err != nil {
		t.Fatalf("MarkSyncCompleted full: %v", err)
	}
	if err := s.MarkSyncCompleted("custom", "linear", 4000); err != nil {
		t.Fatalf("MarkSyncCompleted custom: %v", err)
	}

	after, err := s.GetSyncScheduleConfig()
	if err != nil {
		t.Fatalf("get after mark: %v", err)
	}
	if after.LastLocalRunAt != 1000 || after.LastQuickRunAt != 2000 || after.LastFullRunAt != 3000 {
		t.Fatalf("unexpected built-in last run times: %+v", after)
	}
	if after.CustomSyncs[0].LastRunAt != 4000 {
		t.Fatalf("expected linear last_run_at=4000, got %d", after.CustomSyncs[0].LastRunAt)
	}
}
