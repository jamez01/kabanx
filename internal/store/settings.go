package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

const keyDiscoveryConfig = "discovery_config"

type DiscoveryConfig struct {
	WorkspaceDirs   []string `json:"workspace_dirs"`
	DocsDirs        []string `json:"docs_dirs"`
	IncludeGitHub   bool     `json:"include_github"`
	IncludeClaude   bool     `json:"include_claude_md"`
	Prompt          string   `json:"prompt"`
	DefaultStatus   string   `json:"default_status"`
	ScheduleMode    string   `json:"schedule_mode"`     // "off", "1h", "4h", "daily"
	ScheduleQuickGH bool     `json:"schedule_quick_gh"` // true = quick GitHub sync, false = full discovery
	AutoTriage      bool     `json:"auto_triage"`       // false (default) = keep triage cards for manual review
	LastRunAt       int64    `json:"last_run_at"`
}

func DefaultDiscoveryConfig() DiscoveryConfig {
	return DiscoveryConfig{
		WorkspaceDirs:   []string{},
		DocsDirs:        []string{},
		IncludeGitHub:   true,
		IncludeClaude:   true,
		Prompt:          "",
		DefaultStatus:   StatusTriage,
		ScheduleMode:    "off",
		ScheduleQuickGH: true,
	}
}

func (s *Store) ensureSettingsTable() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);`)
	return err
}

func (s *Store) GetSetting(key string) (string, bool, error) {
	if err := s.ensureSettingsTable(); err != nil {
		return "", false, err
	}
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *Store) SetSetting(key, value string) error {
	if err := s.ensureSettingsTable(); err != nil {
		return err
	}
	_, err := s.db.Exec(
		`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, nowUnix(),
	)
	return err
}

func (s *Store) GetDiscoveryConfig() (DiscoveryConfig, error) {
	cfg := DefaultDiscoveryConfig()
	raw, ok, err := s.GetSetting(keyDiscoveryConfig)
	if err != nil || !ok {
		return cfg, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultDiscoveryConfig(), nil
	}
	if cfg.WorkspaceDirs == nil {
		cfg.WorkspaceDirs = []string{}
	}
	if cfg.DocsDirs == nil {
		cfg.DocsDirs = []string{}
	}
	if cfg.DefaultStatus != StatusReady && cfg.DefaultStatus != StatusTriage {
		cfg.DefaultStatus = StatusTriage
	}
	if cfg.ScheduleMode == "" {
		cfg.ScheduleMode = "off"
	}
	return cfg, nil
}

func (s *Store) SaveDiscoveryConfig(cfg DiscoveryConfig) error {
	if cfg.WorkspaceDirs == nil {
		cfg.WorkspaceDirs = []string{}
	}
	if cfg.DocsDirs == nil {
		cfg.DocsDirs = []string{}
	}
	if cfg.DefaultStatus != StatusReady && cfg.DefaultStatus != StatusTriage {
		cfg.DefaultStatus = StatusTriage
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting(keyDiscoveryConfig, string(raw))
}

const keyGitHubSyncState = "github_sync_state"

type GitHubSyncState struct {
	NotificationsETag string `json:"notifications_etag,omitempty"`
	LastModified      string `json:"last_modified,omitempty"`
	LastCheckedAt     int64  `json:"last_checked_at,omitempty"`
	LastWatermarkAt   int64  `json:"last_watermark_at,omitempty"`
	LastStatus        string `json:"last_status,omitempty"`
	PollIntervalSec   int    `json:"poll_interval_sec,omitempty"`
}

func (s *Store) GetGitHubSyncState() (GitHubSyncState, error) {
	var st GitHubSyncState
	raw, ok, err := s.GetSetting(keyGitHubSyncState)
	if err != nil || !ok {
		return st, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return GitHubSyncState{}, nil
	}
	return st, nil
}

func (s *Store) SaveGitHubSyncState(st GitHubSyncState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.SetSetting(keyGitHubSyncState, string(raw))
}

const keyAIConfig = "ai_config"

type AIConfig struct {
	WorkerProvider   string `json:"worker_provider"`   // claude, opencode, agy, codex, gemini
	WorkerModel      string `json:"worker_model"`      // optional model override
	ManagerProvider  string `json:"manager_provider"`  // empty = same as worker_provider
	DiscoverProvider string `json:"discover_provider"` // empty = same as worker_provider
}

func DefaultAIConfig() AIConfig {
	return AIConfig{
		WorkerProvider: "claude",
	}
}

func (s *Store) GetAIConfig() (AIConfig, error) {
	cfg := DefaultAIConfig()
	raw, ok, err := s.GetSetting(keyAIConfig)
	if err != nil || !ok {
		return cfg, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultAIConfig(), nil
	}
	if cfg.WorkerProvider == "" {
		cfg.WorkerProvider = "claude"
	}
	return cfg, nil
}

func (s *Store) SaveAIConfig(cfg AIConfig) error {
	if cfg.WorkerProvider == "" {
		cfg.WorkerProvider = "claude"
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting(keyAIConfig, string(raw))
}
