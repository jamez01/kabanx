package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"kabanx/internal/store"
)

const (
	codexBeginMarker = "# BEGIN KABANX MANAGED MCP SERVERS"
	codexEndMarker   = "# END KABANX MANAGED MCP SERVERS"
)

// MCPSyncResult reports the outcome of syncing global MCP configuration for a CLI provider.
type MCPSyncResult struct {
	ProviderID string `json:"provider_id"`
	Name       string `json:"name"`
	Strategy   string `json:"strategy"`
	ConfigPath string `json:"config_path,omitempty"`
	Synced     bool   `json:"synced"`
	Skipped    bool   `json:"skipped,omitempty"`
	Message    string `json:"message"`
	Error      string `json:"error,omitempty"`
}

// MCPCapabilityNote returns the strategy label and user-facing explanation for providerID.
func MCPCapabilityNote(providerID string) (strategy, note string) {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case IDClaude:
		return "per-run-flag", "Injected per run via --mcp-config (exact per-role isolation, zero global mutation)."
	case IDOpenCode:
		return "global-file", "Synced to OpenCode config JSON on save (shared across roles)."
	case IDAgy:
		return "cli-reg", "Registered via `agy mcp add` on save (kabanx always active)."
	case IDCodex:
		return "global-file", "Synced to managed TOML block in config.toml on save (shared across roles)."
	case IDGemini:
		return "global-file", "Synced to mcpServers in settings.json on save (shared across roles)."
	default:
		return "unknown", "Unknown provider MCP strategy."
	}
}

// MCPConfigPath resolves the OS-specific global MCP configuration file path for providerID.
func MCPConfigPath(providerID string) string {
	home, _ := os.UserHomeDir()
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case IDClaude:
		return "(per-run temp --mcp-config)"
	case IDOpenCode:
		if runtime.GOOS == "windows" {
			if appData := os.Getenv("APPDATA"); appData != "" {
				return filepath.Join(appData, "opencode", "opencode.json")
			}
		}
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "opencode", "opencode.json")
		}
		if home != "" {
			return filepath.Join(home, ".config", "opencode", "opencode.json")
		}
		return ""
	case IDAgy:
		if home != "" {
			return filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
		}
		return ""
	case IDCodex:
		if home != "" {
			return filepath.Join(home, ".codex", "config.toml")
		}
		return ""
	case IDGemini:
		if home != "" {
			return filepath.Join(home, ".gemini", "settings.json")
		}
		return ""
	default:
		return ""
	}
}

// HasRoleToggleConflict returns true if any custom MCP server has differing
// worker/manager/discovery toggles (relevant for global-config CLIs).
func HasRoleToggleConflict(cfg store.MCPConfig) bool {
	for _, srv := range cfg.Servers {
		if srv.Builtin || srv.ID == store.BuiltinKabanx {
			continue
		}
		if !(srv.EnabledWorker == srv.EnabledManager && srv.EnabledManager == srv.EnabledDiscovery) {
			return true
		}
	}
	return false
}

// BuildMCPJSONForRole produces a Claude/standard MCP JSON payload containing
// the built-in kabanx server (always enabled) plus any custom servers enabled for role.
func BuildMCPJSONForRole(cfg store.MCPConfig, role, exePath, dbPath string) ([]byte, error) {
	servers := map[string]any{
		store.BuiltinKabanx: map[string]any{
			"command": exePath,
			"args":    []string{"mcp", "--db", dbPath},
		},
	}
	for _, srv := range cfg.Servers {
		if srv.Builtin || srv.ID == store.BuiltinKabanx {
			continue
		}
		if !srv.EnabledForRole(role) {
			continue
		}
		servers[srv.ID] = standardMCPEntry(srv)
	}
	return json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
}

func standardMCPEntry(srv store.MCPServerConfig) map[string]any {
	if srv.Transport == store.TransportHTTP || srv.Transport == store.TransportSSE {
		entry := map[string]any{
			"type": srv.Transport,
			"url":  srv.URL,
		}
		if len(srv.Headers) > 0 {
			entry["headers"] = srv.Headers
		}
		return entry
	}
	entry := map[string]any{
		"command": srv.Command,
		"args":    srv.Args,
	}
	if len(srv.Env) > 0 {
		entry["env"] = srv.Env
	}
	return entry
}

func openCodeMCPEntry(srv store.MCPServerConfig, exePath, dbPath string) map[string]any {
	if srv.Builtin || srv.ID == store.BuiltinKabanx {
		return map[string]any{
			"type":    "local",
			"command": []string{exePath, "mcp", "--db", dbPath},
			"enabled": true,
		}
	}
	if srv.Transport == store.TransportHTTP || srv.Transport == store.TransportSSE {
		entry := map[string]any{
			"type":    "remote",
			"url":     srv.URL,
			"enabled": true,
		}
		if len(srv.Headers) > 0 {
			entry["headers"] = srv.Headers
		}
		return entry
	}
	cmd := make([]string, 0, 1+len(srv.Args))
	cmd = append(cmd, srv.Command)
	cmd = append(cmd, srv.Args...)
	entry := map[string]any{
		"type":    "local",
		"command": cmd,
		"enabled": true,
	}
	if len(srv.Env) > 0 {
		entry["environment"] = srv.Env
	}
	return entry
}

// WriteTempMCPConfigForRole writes a 0600 temporary MCP JSON config file for role
// and returns its path and cleanup function.
func WriteTempMCPConfigForRole(cfg store.MCPConfig, role, exePath, dbPath string) (string, func(), error) {
	raw, err := BuildMCPJSONForRole(cfg, role, exePath, dbPath)
	if err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp("", "kabanx-mcp-*.json")
	if err != nil {
		return "", nil, err
	}
	path := f.Name()
	_ = os.Chmod(path, 0o600)
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", nil, err
	}
	_ = f.Close()
	return path, func() { _ = os.Remove(path) }, nil
}

// effectiveGlobalServers returns built-in kabanx plus any custom server enabled
// for at least one role (used for CLIs whose MCP config is global rather than per-run).
func effectiveGlobalServers(cfg store.MCPConfig) []store.MCPServerConfig {
	out := []store.MCPServerConfig{store.BuiltinKabanxMCP()}
	for _, srv := range cfg.Servers {
		if srv.Builtin || srv.ID == store.BuiltinKabanx {
			continue
		}
		if srv.EnabledWorker || srv.EnabledManager || srv.EnabledDiscovery {
			out = append(out, srv)
		}
	}
	return out
}

// SyncGlobalMCPConfigs syncs cfg to all installed non-flag AI CLIs.
// Claude Code uses per-run --mcp-config and is marked skipped (always isolated).
func SyncGlobalMCPConfigs(cfg store.MCPConfig, exePath, dbPath string) []MCPSyncResult {
	providers := DetectAll()
	results := make([]MCPSyncResult, 0, len(providers))
	for _, p := range providers {
		if !p.Found {
			continue
		}
		res := MCPSyncResult{
			ProviderID: p.ID,
			Name:       p.Name,
			Strategy:   p.MCPStrategy,
			ConfigPath: p.MCPConfigPath,
		}
		switch p.ID {
		case IDClaude:
			res.Skipped = true
			res.Message = "Uses per-run --mcp-config (no global sync needed)."
		case IDOpenCode:
			if err := SyncOpenCodeMCPConfig(p.MCPConfigPath, cfg, exePath, dbPath); err != nil {
				res.Error = err.Error()
			} else {
				res.Synced = true
				res.Message = "Synced to " + p.MCPConfigPath
			}
		case IDGemini:
			if err := SyncGeminiMCPConfig(p.MCPConfigPath, cfg, exePath, dbPath); err != nil {
				res.Error = err.Error()
			} else {
				res.Synced = true
				res.Message = "Synced to " + p.MCPConfigPath
			}
		case IDCodex:
			if err := SyncCodexMCPConfig(p.MCPConfigPath, cfg, exePath, dbPath); err != nil {
				res.Error = err.Error()
			} else {
				res.Synced = true
				res.Message = "Synced to " + p.MCPConfigPath
			}
		case IDAgy:
			if err := SyncAgyMCPConfig(p.MCPConfigPath, cfg, exePath, dbPath); err != nil {
				res.Error = err.Error()
			} else {
				res.Synced = true
				res.Message = "Synced to " + p.MCPConfigPath
			}
		default:
			res.Skipped = true
			res.Message = "No automatic MCP sync adapter."
		}
		results = append(results, res)
	}
	return results
}

func backupOnce(path string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	bak := path + ".kabanx.bak"
	if _, err := os.Stat(bak); err == nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(bak, data, 0o600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".kabanx-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := os.Chmod(tmpName, perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func loadJSONMap(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return map[string]any{}, nil
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, nil
}

func managedStatePath(configPath string) string {
	return configPath + ".kabanx.managed.json"
}

func loadManagedIDs(configPath string) []string {
	data, err := os.ReadFile(managedStatePath(configPath))
	if err != nil {
		return nil
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil {
		return nil
	}
	return ids
}

func saveManagedIDs(configPath string, ids []string) error {
	sort.Strings(ids)
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return writeFileAtomic(managedStatePath(configPath), append(raw, '\n'), 0o600)
}

func mergeAndPruneManaged(configPath string, target map[string]any, desired map[string]any) []string {
	for _, oldID := range loadManagedIDs(configPath) {
		if _, keep := desired[oldID]; !keep {
			delete(target, oldID)
		}
	}
	ids := make([]string, 0, len(desired))
	for id, entry := range desired {
		target[id] = entry
		ids = append(ids, id)
	}
	return ids
}

// SyncGeminiMCPConfig merges kabanx-managed MCP servers into Gemini CLI's settings.json,
// pruning servers previously managed by kabanx that were disabled or removed.
func SyncGeminiMCPConfig(path string, cfg store.MCPConfig, exePath, dbPath string) error {
	return syncStandardJSONMCPConfig(path, "gemini config path unavailable", cfg, exePath, dbPath)
}

// SyncAgyMCPConfig merges kabanx-managed MCP servers into Antigravity's mcp_config.json,
// pruning servers previously managed by kabanx that were disabled or removed.
func SyncAgyMCPConfig(path string, cfg store.MCPConfig, exePath, dbPath string) error {
	return syncStandardJSONMCPConfig(path, "antigravity config path unavailable", cfg, exePath, dbPath)
}

func syncStandardJSONMCPConfig(path, emptyErr string, cfg store.MCPConfig, exePath, dbPath string) error {
	if path == "" {
		return fmt.Errorf("%s", emptyErr)
	}
	if err := backupOnce(path); err != nil {
		return err
	}
	root, err := loadJSONMap(path)
	if err != nil {
		return err
	}
	servers, _ := root["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	desired := map[string]any{
		store.BuiltinKabanx: map[string]any{
			"command": exePath,
			"args":    []string{"mcp", "--db", dbPath},
		},
	}
	for _, srv := range effectiveGlobalServers(cfg) {
		if srv.Builtin || srv.ID == store.BuiltinKabanx {
			continue
		}
		desired[srv.ID] = standardMCPEntry(srv)
	}
	managedIDs := mergeAndPruneManaged(path, servers, desired)
	root["mcpServers"] = servers
	raw, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return saveManagedIDs(path, managedIDs)
}

// SyncOpenCodeMCPConfig merges kabanx-managed MCP servers into OpenCode's opencode.json,
// pruning servers previously managed by kabanx that were disabled or removed.
func SyncOpenCodeMCPConfig(path string, cfg store.MCPConfig, exePath, dbPath string) error {
	if path == "" {
		return fmt.Errorf("opencode config path unavailable")
	}
	if err := backupOnce(path); err != nil {
		return err
	}
	root, err := loadJSONMap(path)
	if err != nil {
		return err
	}
	mcpMap, _ := root["mcp"].(map[string]any)
	if mcpMap == nil {
		mcpMap = map[string]any{}
	}
	desired := make(map[string]any)
	for _, srv := range effectiveGlobalServers(cfg) {
		desired[srv.ID] = openCodeMCPEntry(srv, exePath, dbPath)
	}
	managedIDs := mergeAndPruneManaged(path, mcpMap, desired)
	root["mcp"] = mcpMap
	raw, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return saveManagedIDs(path, managedIDs)
}

// SyncCodexMCPConfig updates a managed block in Codex's config.toml while preserving
// all user-authored TOML outside the block.
func SyncCodexMCPConfig(path string, cfg store.MCPConfig, exePath, dbPath string) error {
	if path == "" {
		return fmt.Errorf("codex config path unavailable")
	}
	if err := backupOnce(path); err != nil {
		return err
	}
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !os.IsNotExist(err) {
		return err
	}

	block := renderCodexMCPBlock(cfg, exePath, dbPath)
	updated := replaceManagedBlock(existing, codexBeginMarker, codexEndMarker, block)
	return writeFileAtomic(path, []byte(updated), 0o600)
}

func renderCodexMCPBlock(cfg store.MCPConfig, exePath, dbPath string) string {
	var b strings.Builder
	b.WriteString(codexBeginMarker + "\n")
	for _, srv := range effectiveGlobalServers(cfg) {
		b.WriteString(fmt.Sprintf("[mcp_servers.%s]\n", srv.ID))
		if srv.Builtin || srv.ID == store.BuiltinKabanx {
			b.WriteString(fmt.Sprintf("command = %s\n", tomlQuote(exePath)))
			b.WriteString(fmt.Sprintf("args = [%s, %s, %s]\n\n", tomlQuote("mcp"), tomlQuote("--db"), tomlQuote(dbPath)))
			continue
		}
		if srv.Transport == store.TransportHTTP || srv.Transport == store.TransportSSE {
			b.WriteString(fmt.Sprintf("url = %s\n", tomlQuote(srv.URL)))
			if len(srv.Headers) > 0 {
				keys := sortedKeys(srv.Headers)
				b.WriteString(fmt.Sprintf("[mcp_servers.%s.http_headers]\n", srv.ID))
				for _, k := range keys {
					b.WriteString(fmt.Sprintf("%s = %s\n", tomlQuote(k), tomlQuote(srv.Headers[k])))
				}
			}
			b.WriteString("\n")
			continue
		}
		b.WriteString(fmt.Sprintf("command = %s\n", tomlQuote(srv.Command)))
		quotedArgs := make([]string, 0, len(srv.Args))
		for _, a := range srv.Args {
			quotedArgs = append(quotedArgs, tomlQuote(a))
		}
		b.WriteString(fmt.Sprintf("args = [%s]\n", strings.Join(quotedArgs, ", ")))
		if len(srv.Env) > 0 {
			keys := sortedKeys(srv.Env)
			b.WriteString(fmt.Sprintf("[mcp_servers.%s.env]\n", srv.ID))
			for _, k := range keys {
				b.WriteString(fmt.Sprintf("%s = %s\n", tomlQuote(k), tomlQuote(srv.Env[k])))
			}
		}
		b.WriteString("\n")
	}
	b.WriteString(codexEndMarker + "\n")
	return b.String()
}

func replaceManagedBlock(existing, begin, end, block string) string {
	startIdx := strings.Index(existing, begin)
	endIdx := strings.Index(existing, end)
	if startIdx >= 0 && endIdx > startIdx {
		afterEnd := endIdx + len(end)
		if afterEnd < len(existing) && existing[afterEnd] == '\n' {
			afterEnd++
		}
		return existing[:startIdx] + block + existing[afterEnd:]
	}
	if strings.TrimSpace(existing) == "" {
		return block
	}
	if !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	return existing + "\n" + block
}

func tomlQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
