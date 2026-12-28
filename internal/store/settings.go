package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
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

func (s *Store) GetSetting(key string) (string, bool, error) {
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
	WorkerProvider    string   `json:"worker_provider"`    // default agent (claude, opencode, agy, codex, gemini)
	WorkerModel       string   `json:"worker_model"`       // optional model override for default agent
	ManagerProvider   string   `json:"manager_provider"`   // empty = same as worker_provider
	ManagerModel      string   `json:"manager_model"`      // optional model override for manager agent
	DiscoverProvider  string   `json:"discover_provider"`  // empty = same as worker_provider
	DiscoverModel     string   `json:"discover_model"`     // optional model override for discovery agent
	DisabledProviders []string `json:"disabled_providers"` // provider IDs disabled by user
}

func DefaultAIConfig() AIConfig {
	return AIConfig{
		WorkerProvider:    "claude",
		DisabledProviders: []string{},
	}
}

func normalizeAIConfig(cfg AIConfig) AIConfig {
	cfg.WorkerProvider = strings.ToLower(strings.TrimSpace(cfg.WorkerProvider))
	if cfg.WorkerProvider == "" {
		cfg.WorkerProvider = "claude"
	}
	cfg.WorkerModel = strings.TrimSpace(cfg.WorkerModel)
	cfg.ManagerProvider = strings.ToLower(strings.TrimSpace(cfg.ManagerProvider))
	cfg.ManagerModel = strings.TrimSpace(cfg.ManagerModel)
	cfg.DiscoverProvider = strings.ToLower(strings.TrimSpace(cfg.DiscoverProvider))
	cfg.DiscoverModel = strings.TrimSpace(cfg.DiscoverModel)
	seen := make(map[string]bool)
	out := make([]string, 0, len(cfg.DisabledProviders))
	for _, raw := range cfg.DisabledProviders {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" || seen[id] || id == cfg.WorkerProvider {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	cfg.DisabledProviders = out
	return cfg
}

// DisabledProviderMap returns a lookup map of disabled provider IDs.
func (c AIConfig) DisabledProviderMap() map[string]bool {
	if len(c.DisabledProviders) == 0 {
		return nil
	}
	m := make(map[string]bool, len(c.DisabledProviders))
	for _, id := range c.DisabledProviders {
		id = strings.ToLower(strings.TrimSpace(id))
		if id != "" {
			m[id] = true
		}
	}
	return m
}

// IsProviderEnabled reports whether id is not in DisabledProviders.
func (c AIConfig) IsProviderEnabled(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, d := range c.DisabledProviders {
		if strings.ToLower(strings.TrimSpace(d)) == id {
			return false
		}
	}
	return true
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
	return normalizeAIConfig(cfg), nil
}

func (s *Store) SaveAIConfig(cfg AIConfig) error {
	cfg = normalizeAIConfig(cfg)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting(keyAIConfig, string(raw))
}

// --- Global Tool Permissions ---

const keyGlobalToolPermissions = "global_tool_permissions"

const (
	RoleWorker    = "worker"
	RoleManager   = "manager"
	RoleDiscovery = "discovery"
)

type RoleToolPermissions struct {
	Worker    string `json:"worker"`
	Manager   string `json:"manager"`
	Discovery string `json:"discovery"`
}

func DefaultRoleToolPermissions() RoleToolPermissions {
	return RoleToolPermissions{
		Worker:    "Read,Edit,Write,Grep,Glob,mcp__kabanx__*,Bash(git status *),Bash(git diff *),Bash(git log *),Bash(git branch *)",
		Manager:   "mcp__kabanx__*,Read,Bash(git status *),Bash(git log *)",
		Discovery: "Read,Grep,Glob,mcp__kabanx__*,Bash(git log *),Bash(git status *),Bash(git branch *),Bash(git remote *)",
	}
}

func (s *Store) GetRoleToolPermissions() (RoleToolPermissions, error) {
	cfg := DefaultRoleToolPermissions()
	raw, ok, err := s.GetSetting(keyGlobalToolPermissions)
	if err != nil || !ok {
		return cfg, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultRoleToolPermissions(), nil
	}
	defs := DefaultRoleToolPermissions()
	if strings.TrimSpace(cfg.Worker) == "" {
		cfg.Worker = defs.Worker
	}
	if strings.TrimSpace(cfg.Manager) == "" {
		cfg.Manager = defs.Manager
	}
	if strings.TrimSpace(cfg.Discovery) == "" {
		cfg.Discovery = defs.Discovery
	}
	return cfg, nil
}

func (s *Store) SaveRoleToolPermissions(cfg RoleToolPermissions) error {
	defs := DefaultRoleToolPermissions()
	cfg.Worker = strings.TrimSpace(cfg.Worker)
	if cfg.Worker == "" {
		cfg.Worker = defs.Worker
	}
	cfg.Manager = strings.TrimSpace(cfg.Manager)
	if cfg.Manager == "" {
		cfg.Manager = defs.Manager
	}
	cfg.Discovery = strings.TrimSpace(cfg.Discovery)
	if cfg.Discovery == "" {
		cfg.Discovery = defs.Discovery
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting(keyGlobalToolPermissions, string(raw))
}

// --- Global MCP Settings ---

const (
	keyMCPConfig   = "mcp_config"
	BuiltinKabanx  = "kabanx"
	TransportStdio = "stdio"
	TransportHTTP  = "http"
	TransportSSE   = "sse"
)

var validMCPIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

type MCPServerConfig struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Transport        string            `json:"transport"` // "stdio" | "http" | "sse"
	Command          string            `json:"command,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	URL              string            `json:"url,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	Builtin          bool              `json:"builtin,omitempty"`
	EnabledWorker    bool              `json:"enabled_worker"`
	EnabledManager   bool              `json:"enabled_manager"`
	EnabledDiscovery bool              `json:"enabled_discovery"`
}

type MCPConfig struct {
	Servers []MCPServerConfig `json:"servers"`
}

func BuiltinKabanxMCP() MCPServerConfig {
	return MCPServerConfig{
		ID:               BuiltinKabanx,
		Name:             "kabanx (Built-in)",
		Transport:        TransportStdio,
		Command:          "(managed automatically)",
		Args:             []string{},
		Env:              map[string]string{},
		Headers:          map[string]string{},
		Builtin:          true,
		EnabledWorker:    true,
		EnabledManager:   true,
		EnabledDiscovery: true,
	}
}

func DefaultMCPConfig() MCPConfig {
	return MCPConfig{
		Servers: []MCPServerConfig{BuiltinKabanxMCP()},
	}
}

func (c MCPServerConfig) EnabledForRole(role string) bool {
	if c.Builtin || c.ID == BuiltinKabanx {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleWorker:
		return c.EnabledWorker
	case RoleManager:
		return c.EnabledManager
	case RoleDiscovery:
		return c.EnabledDiscovery
	default:
		return false
	}
}

func (c MCPConfig) EnabledServersForRole(role string) []MCPServerConfig {
	out := make([]MCPServerConfig, 0, len(c.Servers))
	for _, srv := range c.Servers {
		if srv.EnabledForRole(role) {
			out = append(out, srv)
		}
	}
	return out
}

func (c MCPConfig) EnabledToolWildcards(role string) []string {
	var out []string
	for _, srv := range c.Servers {
		if srv.EnabledForRole(role) && srv.ID != "" {
			out = append(out, "mcp__"+srv.ID+"__*")
		}
	}
	return out
}

// NormalizeAndValidateMCPConfig guarantees kabanx is always present and enabled
// for every role, and validates all custom MCP server entries.
func NormalizeAndValidateMCPConfig(cfg MCPConfig) (MCPConfig, error) {
	seen := make(map[string]bool)
	out := make([]MCPServerConfig, 0, len(cfg.Servers)+1)
	out = append(out, BuiltinKabanxMCP())
	seen[BuiltinKabanx] = true

	for _, srv := range cfg.Servers {
		id := strings.ToLower(strings.TrimSpace(srv.ID))
		if id == BuiltinKabanx || srv.Builtin {
			continue
		}
		if id == "" {
			return MCPConfig{}, errors.New("MCP server ID is required")
		}
		if !validMCPIDRe.MatchString(id) {
			return MCPConfig{}, fmt.Errorf("invalid MCP server ID %q (use lowercase letters, digits, hyphens, underscores)", srv.ID)
		}
		if seen[id] {
			return MCPConfig{}, fmt.Errorf("duplicate MCP server ID %q", id)
		}
		seen[id] = true

		srv.ID = id
		srv.Name = strings.TrimSpace(srv.Name)
		if srv.Name == "" {
			srv.Name = id
		}
		srv.Builtin = false
		srv.Transport = strings.ToLower(strings.TrimSpace(srv.Transport))
		if srv.Transport == "" {
			srv.Transport = TransportStdio
		}
		if srv.Args == nil {
			srv.Args = []string{}
		}
		if srv.Env == nil {
			srv.Env = map[string]string{}
		}
		if srv.Headers == nil {
			srv.Headers = map[string]string{}
		}

		switch srv.Transport {
		case TransportStdio:
			srv.Command = strings.TrimSpace(srv.Command)
			if srv.Command == "" {
				return MCPConfig{}, fmt.Errorf("MCP server %q: command is required for stdio transport", id)
			}
			srv.URL = ""
			srv.Headers = map[string]string{}
		case TransportHTTP, TransportSSE:
			srv.URL = strings.TrimSpace(srv.URL)
			if !strings.HasPrefix(srv.URL, "http://") && !strings.HasPrefix(srv.URL, "https://") {
				return MCPConfig{}, fmt.Errorf("MCP server %q: valid http:// or https:// URL is required for %s transport", id, srv.Transport)
			}
			srv.Command = ""
			srv.Args = []string{}
			srv.Env = map[string]string{}
		default:
			return MCPConfig{}, fmt.Errorf("MCP server %q: unsupported transport %q", id, srv.Transport)
		}

		out = append(out, srv)
	}
	return MCPConfig{Servers: out}, nil
}

func (s *Store) GetMCPConfig() (MCPConfig, error) {
	cfg := DefaultMCPConfig()
	raw, ok, err := s.GetSetting(keyMCPConfig)
	if err != nil || !ok {
		return cfg, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultMCPConfig(), nil
	}
	norm, err := NormalizeAndValidateMCPConfig(cfg)
	if err != nil {
		return DefaultMCPConfig(), nil
	}
	return norm, nil
}

func (s *Store) SaveMCPConfig(cfg MCPConfig) error {
	norm, err := NormalizeAndValidateMCPConfig(cfg)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return err
	}
	return s.SetSetting(keyMCPConfig, string(raw))
}

// --- Prompt Configurator ---

const keyPromptConfig = "prompt_config"

type PromptConfig struct {
	Worker    string `json:"worker"`
	Manager   string `json:"manager"`
	Discovery string `json:"discovery"`
}

func DefaultPromptConfig() PromptConfig {
	return PromptConfig{
		Worker:    "Keep changes minimal and focused on the task. Run relevant tests or checks before moving the task to review. Leave a concise handoff summary describing files changed, verification performed, and any remaining risks.",
		Manager:   "Prioritize critical-path and high-priority (P1/P2) tasks first. When breaking down large triage items, create small, independently testable child tasks. Keep concurrency safe (max 1 active task per repository).",
		Discovery: "Focus on high-signal, verified-incomplete items belonging to the user. Merge duplicate references from GitHub, notes, and local repos into a single card with all source links cited.",
	}
}

func (c PromptConfig) ForRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleWorker:
		return strings.TrimSpace(c.Worker)
	case RoleManager:
		return strings.TrimSpace(c.Manager)
	case RoleDiscovery:
		return strings.TrimSpace(c.Discovery)
	default:
		return ""
	}
}

func (s *Store) GetPromptConfig() (PromptConfig, error) {
	cfg := DefaultPromptConfig()
	raw, ok, err := s.GetSetting(keyPromptConfig)
	if err != nil || !ok {
		return cfg, err
	}
	// Preserve intentionally cleared strings once saved.
	var saved PromptConfig
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return DefaultPromptConfig(), nil
	}
	return saved, nil
}

func (s *Store) SavePromptConfig(cfg PromptConfig) error {
	cfg.Worker = strings.TrimSpace(cfg.Worker)
	cfg.Manager = strings.TrimSpace(cfg.Manager)
	cfg.Discovery = strings.TrimSpace(cfg.Discovery)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting(keyPromptConfig, string(raw))
}

// --- Multiple Sync Schedules ---

const (
	keySyncScheduleConfig = "sync_schedule_config"

	SyncScheduleOff   = "off"
	SyncSchedule30m   = "30m"
	SyncSchedule1h    = "1h"
	SyncSchedule2h    = "2h"
	SyncSchedule4h    = "4h"
	SyncScheduleDaily = "daily"
)

type CustomSyncItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Schedule  string `json:"schedule"` // "off", "30m", "1h", "2h", "4h", "daily"
	Prompt    string `json:"prompt"`
	LastRunAt int64  `json:"last_run_at,omitempty"`
}

type SyncScheduleConfig struct {
	LocalSync       string           `json:"local_sync"`
	QuickGitHubSync string           `json:"quick_github_sync"`
	FullGitHubSync  string           `json:"full_github_sync"`
	LastLocalRunAt  int64            `json:"last_local_run_at,omitempty"`
	LastQuickRunAt  int64            `json:"last_quick_run_at,omitempty"`
	LastFullRunAt   int64            `json:"last_full_run_at,omitempty"`
	CustomSyncs     []CustomSyncItem `json:"custom_syncs"`
}

func DefaultSyncScheduleConfig() SyncScheduleConfig {
	return SyncScheduleConfig{
		LocalSync:       SyncSchedule30m,
		QuickGitHubSync: SyncSchedule1h,
		FullGitHubSync:  SyncScheduleDaily,
		CustomSyncs:     []CustomSyncItem{},
	}
}

func IsValidSyncSchedule(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case SyncScheduleOff, SyncSchedule30m, SyncSchedule1h, SyncSchedule2h, SyncSchedule4h, SyncScheduleDaily:
		return true
	default:
		return false
	}
}

func SyncIntervalDuration(mode string) (time.Duration, bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case SyncSchedule30m:
		return 30 * time.Minute, true
	case SyncSchedule1h:
		return time.Hour, true
	case SyncSchedule2h:
		return 2 * time.Hour, true
	case SyncSchedule4h:
		return 4 * time.Hour, true
	case SyncScheduleDaily:
		return 24 * time.Hour, true
	default:
		return 0, false
	}
}

func NormalizeSyncScheduleConfig(cfg SyncScheduleConfig) SyncScheduleConfig {
	defs := DefaultSyncScheduleConfig()
	cfg.LocalSync = strings.ToLower(strings.TrimSpace(cfg.LocalSync))
	if !IsValidSyncSchedule(cfg.LocalSync) {
		cfg.LocalSync = defs.LocalSync
	}
	cfg.QuickGitHubSync = strings.ToLower(strings.TrimSpace(cfg.QuickGitHubSync))
	if !IsValidSyncSchedule(cfg.QuickGitHubSync) {
		cfg.QuickGitHubSync = defs.QuickGitHubSync
	}
	cfg.FullGitHubSync = strings.ToLower(strings.TrimSpace(cfg.FullGitHubSync))
	if !IsValidSyncSchedule(cfg.FullGitHubSync) {
		cfg.FullGitHubSync = defs.FullGitHubSync
	}
	if cfg.CustomSyncs == nil {
		cfg.CustomSyncs = []CustomSyncItem{}
	}
	seen := make(map[string]bool, len(cfg.CustomSyncs))
	cleaned := make([]CustomSyncItem, 0, len(cfg.CustomSyncs))
	for _, item := range cfg.CustomSyncs {
		item.ID = strings.TrimSpace(item.ID)
		item.Name = strings.TrimSpace(item.Name)
		item.Prompt = strings.TrimSpace(item.Prompt)
		item.Schedule = strings.ToLower(strings.TrimSpace(item.Schedule))
		if item.ID == "" {
			if item.Name != "" {
				item.ID = generateSyncID()
			} else {
				continue
			}
		}
		if seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		if item.Name == "" {
			item.Name = item.ID
		}
		if !IsValidSyncSchedule(item.Schedule) {
			item.Schedule = SyncScheduleOff
		}
		cleaned = append(cleaned, item)
	}
	cfg.CustomSyncs = cleaned
	return cfg
}

func generateSyncID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("sync_%d", time.Now().UnixNano())
	}
	return "sync_" + hex.EncodeToString(b)
}

func (s *Store) GetSyncScheduleConfig() (SyncScheduleConfig, error) {
	cfg := DefaultSyncScheduleConfig()
	raw, ok, err := s.GetSetting(keySyncScheduleConfig)
	if err != nil || !ok {
		return cfg, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultSyncScheduleConfig(), nil
	}
	return NormalizeSyncScheduleConfig(cfg), nil
}

func (s *Store) SaveSyncScheduleConfig(cfg SyncScheduleConfig) error {
	cfg = NormalizeSyncScheduleConfig(cfg)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting(keySyncScheduleConfig, string(raw))
}

func (s *Store) MarkSyncCompleted(mode, customID string, completedAt int64) error {
	cfg, err := s.GetSyncScheduleConfig()
	if err != nil {
		return err
	}
	if completedAt <= 0 {
		completedAt = nowUnix()
	}
	switch mode {
	case "local":
		cfg.LastLocalRunAt = completedAt
	case "github":
		cfg.LastQuickRunAt = completedAt
	case "full":
		cfg.LastFullRunAt = completedAt
	case "custom":
		for i := range cfg.CustomSyncs {
			if cfg.CustomSyncs[i].ID == customID {
				cfg.CustomSyncs[i].LastRunAt = completedAt
				break
			}
		}
	default:
		return nil
	}
	return s.SaveSyncScheduleConfig(cfg)
}
