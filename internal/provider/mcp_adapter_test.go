package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kabanx/internal/store"
)

func TestBuildMCPJSONForRole(t *testing.T) {
	cfg := store.MCPConfig{
		Servers: []store.MCPServerConfig{
			store.BuiltinKabanxMCP(),
			{
				ID:               "context7",
				Transport:        store.TransportStdio,
				Command:          "npx",
				Args:             []string{"-y", "@upstash/context7-mcp"},
				EnabledWorker:    true,
				EnabledManager:   false,
				EnabledDiscovery: true,
			},
		},
	}

	rawW, err := BuildMCPJSONForRole(cfg, store.RoleWorker, "/usr/bin/kabanx", "/tmp/k.db")
	if err != nil {
		t.Fatalf("BuildMCPJSONForRole worker: %v", err)
	}
	var parsedW struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(rawW, &parsedW); err != nil {
		t.Fatalf("unmarshal worker json: %v", err)
	}
	if _, ok := parsedW.MCPServers["kabanx"]; !ok {
		t.Fatalf("expected built-in kabanx in worker MCP config")
	}
	if _, ok := parsedW.MCPServers["context7"]; !ok {
		t.Fatalf("expected context7 in worker MCP config")
	}

	rawM, err := BuildMCPJSONForRole(cfg, store.RoleManager, "/usr/bin/kabanx", "/tmp/k.db")
	if err != nil {
		t.Fatalf("BuildMCPJSONForRole manager: %v", err)
	}
	var parsedM struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(rawM, &parsedM); err != nil {
		t.Fatalf("unmarshal manager json: %v", err)
	}
	if _, ok := parsedM.MCPServers["kabanx"]; !ok {
		t.Fatalf("expected built-in kabanx in manager MCP config")
	}
	if _, ok := parsedM.MCPServers["context7"]; ok {
		t.Fatalf("did not expect context7 in manager MCP config")
	}

	if !HasRoleToggleConflict(cfg) {
		t.Fatalf("expected role toggle conflict to be detected")
	}
}

func TestSyncJSONConfigsPreservesUserKeys(t *testing.T) {
	dir := t.TempDir()
	cfg := store.MCPConfig{
		Servers: []store.MCPServerConfig{
			store.BuiltinKabanxMCP(),
			{
				ID:            "docs",
				Transport:     store.TransportHTTP,
				URL:           "https://example.com/mcp",
				EnabledWorker: true,
			},
		},
	}

	geminiPath := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(geminiPath, []byte(`{"theme":"dark","mcpServers":{"user-mcp":{"command":"foo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SyncGeminiMCPConfig(geminiPath, cfg, "/bin/kabanx", "/tmp/k.db"); err != nil {
		t.Fatalf("SyncGeminiMCPConfig: %v", err)
	}
	gData, _ := os.ReadFile(geminiPath)
	var gMap map[string]any
	if err := json.Unmarshal(gData, &gMap); err != nil {
		t.Fatal(err)
	}
	if gMap["theme"] != "dark" {
		t.Fatalf("expected theme preserved, got %v", gMap)
	}
	gServers := gMap["mcpServers"].(map[string]any)
	if _, ok := gServers["user-mcp"]; !ok {
		t.Fatalf("expected user-mcp preserved")
	}
	if _, ok := gServers["kabanx"]; !ok {
		t.Fatalf("expected kabanx added")
	}
	if _, ok := gServers["docs"]; !ok {
		t.Fatalf("expected docs added")
	}
	if _, err := os.Stat(geminiPath + ".kabanx.bak"); err != nil {
		t.Fatalf("expected backup file created: %v", err)
	}

	ocPath := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(ocPath, []byte(`{"model":"test/model"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SyncOpenCodeMCPConfig(ocPath, cfg, "/bin/kabanx", "/tmp/k.db"); err != nil {
		t.Fatalf("SyncOpenCodeMCPConfig: %v", err)
	}
	ocData, _ := os.ReadFile(ocPath)
	var ocMap map[string]any
	if err := json.Unmarshal(ocData, &ocMap); err != nil {
		t.Fatal(err)
	}
	if ocMap["model"] != "test/model" {
		t.Fatalf("expected model preserved, got %v", ocMap)
	}
	ocMCP := ocMap["mcp"].(map[string]any)
	if _, ok := ocMCP["kabanx"]; !ok {
		t.Fatalf("expected kabanx in opencode mcp map")
	}
}

func TestSyncCodexTOMLManagedBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	initial := "model = \"o3\"\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := store.MCPConfig{
		Servers: []store.MCPServerConfig{
			store.BuiltinKabanxMCP(),
			{
				ID:            "ctx",
				Transport:     store.TransportStdio,
				Command:       "npx",
				Args:          []string{"-y", "ctx-mcp"},
				Env:           map[string]string{"API_KEY": "secret"},
				EnabledWorker: true,
			},
		},
	}
	if err := SyncCodexMCPConfig(path, cfg, "/bin/kabanx", "/tmp/k.db"); err != nil {
		t.Fatalf("SyncCodexMCPConfig 1: %v", err)
	}
	// Run a second time to verify idempotent block replacement
	if err := SyncCodexMCPConfig(path, cfg, "/bin/kabanx", "/tmp/k.db"); err != nil {
		t.Fatalf("SyncCodexMCPConfig 2: %v", err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	if !strings.Contains(text, `model = "o3"`) {
		t.Fatalf("expected user TOML preserved:\n%s", text)
	}
	if strings.Count(text, codexBeginMarker) != 1 || strings.Count(text, codexEndMarker) != 1 {
		t.Fatalf("expected single managed block:\n%s", text)
	}
	if !strings.Contains(text, "[mcp_servers.kabanx]") || !strings.Contains(text, "[mcp_servers.ctx]") {
		t.Fatalf("expected both servers in managed block:\n%s", text)
	}
}

func TestSyncManagedMCPPrunesRemovedServers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp_config.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"user-own":{"command":"custom"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	withCustom := store.MCPConfig{
		Servers: []store.MCPServerConfig{
			store.BuiltinKabanxMCP(),
			{
				ID:            "ctx",
				Transport:     store.TransportStdio,
				Command:       "npx",
				Args:          []string{"-y", "ctx"},
				EnabledWorker: true,
			},
		},
	}
	if err := SyncAgyMCPConfig(path, withCustom, "/bin/kabanx", "/tmp/k.db"); err != nil {
		t.Fatalf("SyncAgyMCPConfig add: %v", err)
	}
	withoutCustom := store.MCPConfig{
		Servers: []store.MCPServerConfig{store.BuiltinKabanxMCP()},
	}
	if err := SyncAgyMCPConfig(path, withoutCustom, "/bin/kabanx", "/tmp/k.db"); err != nil {
		t.Fatalf("SyncAgyMCPConfig prune: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	servers := root["mcpServers"].(map[string]any)
	if _, ok := servers["ctx"]; ok {
		t.Fatalf("expected removed managed server ctx to be pruned, got %v", servers)
	}
	if _, ok := servers["user-own"]; !ok {
		t.Fatalf("expected user-authored server preserved, got %v", servers)
	}
	if _, ok := servers["kabanx"]; !ok {
		t.Fatalf("expected builtin kabanx preserved, got %v", servers)
	}
}
