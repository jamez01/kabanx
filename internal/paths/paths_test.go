package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func setConfigDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
}

func touchFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func TestDBPathPriority(t *testing.T) {
	cfg := t.TempDir()
	setConfigDir(t, cfg)
	t.Setenv("KABANX_DB", "/tmp/from-kabanx-env.db")
	t.Setenv("CKB_DB", "/tmp/from-legacy-env.db")

	if got := DBPath("/tmp/from-flag.db"); got != "/tmp/from-flag.db" {
		t.Fatalf("flag should win, got %q", got)
	}
	if got := DBPath(""); got != "/tmp/from-kabanx-env.db" {
		t.Fatalf("KABANX_DB should win over CKB_DB, got %q", got)
	}

	t.Setenv("KABANX_DB", "")
	if got := DBPath(""); got != "/tmp/from-legacy-env.db" {
		t.Fatalf("CKB_DB fallback should apply, got %q", got)
	}
}

func TestDBPathLegacyFileFallback(t *testing.T) {
	cfg := t.TempDir()
	setConfigDir(t, cfg)
	t.Setenv("KABANX_DB", "")
	t.Setenv("CKB_DB", "")

	wantDefault := filepath.Join(DataDir(), "kabanx.db")
	wantLegacy := filepath.Join(legacyDataDir(), "ckb.db")

	if got := DBPath(""); got != wantDefault {
		t.Fatalf("when neither exists, want %q, got %q", wantDefault, got)
	}

	touchFile(t, wantLegacy)
	if got := DBPath(""); got != wantLegacy {
		t.Fatalf("when only legacy exists, want %q, got %q", wantLegacy, got)
	}

	touchFile(t, wantDefault)
	if got := DBPath(""); got != wantDefault {
		t.Fatalf("when both exist, want %q, got %q", wantDefault, got)
	}
}
