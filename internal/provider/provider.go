package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	IDClaude   = "claude"
	IDOpenCode = "opencode"
	IDAgy      = "agy"
	IDCodex    = "codex"
	IDGemini   = "gemini"
)

type ProviderInfo struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Binary          string   `json:"binary"`
	Path            string   `json:"path"`
	Found           bool     `json:"found"`
	SupportsMCPFlag bool     `json:"supports_mcp_flag"`
	SupportsMCPReg  bool     `json:"supports_mcp_reg"`
	SupportsEffort  bool     `json:"supports_effort"`
	EffortLevels    []string `json:"effort_levels,omitempty"`
	MCPConfigPath   string   `json:"mcp_config_path"`
	MCPStrategy     string   `json:"mcp_strategy"` // "per-run-flag" | "global-file" | "cli-reg"
	MCPNote         string   `json:"mcp_note"`
	Description     string   `json:"description"`
}

type RunSpec struct {
	Prompt       string
	Model        string
	Effort       string
	AllowedTools string
	MCPConfig    string
	MaxTurns     int
	AddDirs      []string
	NoTools      bool
}

var definitions = []ProviderInfo{
	{
		ID:              IDClaude,
		Name:            "Claude Code",
		Binary:          "claude",
		SupportsMCPFlag: true,
		SupportsMCPReg:  true,
		SupportsEffort:  true,
		EffortLevels:    []string{"low", "medium", "high", "xhigh", "max"},
		Description:     "Anthropic Claude Code CLI (native --mcp-config & --allowedTools)",
	},
	{
		ID:              IDOpenCode,
		Name:            "OpenCode",
		Binary:          "opencode",
		SupportsMCPFlag: false,
		SupportsMCPReg:  true,
		SupportsEffort:  false,
		Description:     "OpenCode multi-model CLI (opencode run --standalone --auto)",
	},
	{
		ID:              IDAgy,
		Name:            "Antigravity",
		Binary:          "agy",
		SupportsMCPFlag: false,
		SupportsMCPReg:  true,
		SupportsEffort:  true,
		EffortLevels:    []string{"none", "low", "medium", "high", "xhigh", "max"},
		Description:     "Google Antigravity CLI (agy -p --mode auto)",
	},
	{
		ID:              IDCodex,
		Name:            "Codex CLI",
		Binary:          "codex",
		SupportsMCPFlag: false,
		SupportsMCPReg:  false,
		SupportsEffort:  true,
		EffortLevels:    []string{"low", "medium", "high"},
		Description:     "OpenAI Codex CLI (codex exec --full-auto)",
	},
	{
		ID:              IDGemini,
		Name:            "Gemini CLI",
		Binary:          "gemini",
		SupportsMCPFlag: false,
		SupportsMCPReg:  false,
		SupportsEffort:  false,
		Description:     "Google Gemini CLI (gemini -p --yolo)",
	},
}

func findBinary(bin string) string {
	if p, err := exec.LookPath(bin); err == nil && p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		localApp := os.Getenv("LOCALAPPDATA")
		appData := os.Getenv("APPDATA")
		for _, base := range []string{localApp, appData} {
			if base != "" {
				candidates = append(candidates,
					filepath.Join(base, "Programs", bin, bin+".exe"),
					filepath.Join(base, "npm", bin+".cmd"),
					filepath.Join(base, "npm", bin+".exe"),
				)
			}
		}
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin", bin+".exe"),
				filepath.Join(home, "."+bin, "bin", bin+".exe"),
			)
		}
	default:
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin", bin),
				filepath.Join(home, "."+bin, "bin", bin),
				filepath.Join(home, ".npm-global", "bin", bin),
				filepath.Join(home, ".local", "share", "mise", "shims", bin),
				filepath.Join(home, ".nvm", "current", "bin", bin),
			)
		}
		candidates = append(candidates,
			"/opt/homebrew/bin/"+bin,
			"/usr/local/bin/"+bin,
			"/usr/bin/"+bin,
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

// DetectAll returns all supported AI providers with their install status and resolved binary path.
func DetectAll() []ProviderInfo {
	out := make([]ProviderInfo, len(definitions))
	for i, def := range definitions {
		p := findBinary(def.Binary)
		def.Path = p
		def.Found = p != ""
		def.MCPConfigPath = MCPConfigPath(def.ID)
		def.MCPStrategy, def.MCPNote = MCPCapabilityNote(def.ID)
		out[i] = def
	}
	return out
}

// Resolve returns the requested provider if installed; otherwise returns an error.
// If preferredID is empty, it picks claude if available, else the first detected provider.
func Resolve(preferredID string) (ProviderInfo, error) {
	return ResolveWithPolicy(preferredID, "", nil)
}

// ResolveWithPolicy resolves an AI provider respecting disabled providers and a default fallback.
//   - If preferredID is non-empty (an explicit per-card override), it must be installed and enabled.
//   - Otherwise, it tries defaultID (if installed and enabled), then claude, then the first installed enabled provider.
func ResolveWithPolicy(preferredID, defaultID string, disabled map[string]bool) (ProviderInfo, error) {
	return resolveFromList(DetectAll(), preferredID, defaultID, disabled)
}

func resolveFromList(all []ProviderInfo, preferredID, defaultID string, disabled map[string]bool) (ProviderInfo, error) {
	isDisabled := func(id string) bool {
		return disabled != nil && disabled[strings.ToLower(strings.TrimSpace(id))]
	}

	pref := strings.ToLower(strings.TrimSpace(preferredID))
	if pref != "" {
		for _, info := range all {
			if info.ID == pref {
				if !info.Found {
					return info, fmt.Errorf("AI provider %q (%s) is not installed or not found in PATH", info.Name, info.Binary)
				}
				if isDisabled(info.ID) {
					return info, fmt.Errorf("AI provider %q is disabled in Settings", info.Name)
				}
				return info, nil
			}
		}
		return ProviderInfo{}, fmt.Errorf("unknown AI provider %q", preferredID)
	}

	def := strings.ToLower(strings.TrimSpace(defaultID))
	if def != "" {
		for _, info := range all {
			if info.ID == def && info.Found && !isDisabled(info.ID) {
				return info, nil
			}
		}
	}

	for _, info := range all {
		if info.ID == IDClaude && info.Found && !isDisabled(info.ID) {
			return info, nil
		}
	}
	for _, info := range all {
		if info.Found && !isDisabled(info.ID) {
			return info, nil
		}
	}
	return ProviderInfo{}, fmt.Errorf("no enabled AI CLI found (check Settings or install claude, opencode, agy, codex, or gemini)")
}

// NormalizeEffort returns effort lowercased if supported by providerID, otherwise "".
func NormalizeEffort(providerID, effort string) string {
	e := strings.ToLower(strings.TrimSpace(effort))
	if e == "" {
		return ""
	}
	pid := strings.ToLower(strings.TrimSpace(providerID))
	for _, def := range definitions {
		if def.ID != pid || !def.SupportsEffort {
			continue
		}
		for _, lvl := range def.EffortLevels {
			if lvl == e {
				return e
			}
		}
		return ""
	}
	return ""
}

// BuildArgs builds the CLI argument slice for executing a headless prompt on providerID.
func BuildArgs(providerID string, spec RunSpec) []string {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	model := strings.TrimSpace(spec.Model)
	effort := NormalizeEffort(pid, spec.Effort)
	switch pid {
	case IDOpenCode:
		args := []string{"run", "--standalone", "--auto", "--format", "json"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, spec.Prompt)
		return args

	case IDAgy:
		args := []string{"-p", spec.Prompt, "--mode", "auto", "--output-format", "json"}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
		for _, d := range spec.AddDirs {
			args = append(args, "--add-dir", d)
		}
		return args

	case IDCodex:
		args := []string{"exec", "--full-auto"}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+effort)
		}
		args = append(args, spec.Prompt)
		return args

	case IDGemini:
		args := []string{"-p", spec.Prompt, "--yolo"}
		if model != "" {
			args = append(args, "-m", model)
		}
		return args

	default: // claude
		args := []string{"-p", spec.Prompt, "--output-format", "json"}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
		if spec.MaxTurns > 0 {
			args = append(args, "--max-turns", fmt.Sprintf("%d", spec.MaxTurns))
		}
		if !spec.NoTools {
			args = append(args, "--permission-mode", "dontAsk")
			if strings.TrimSpace(spec.AllowedTools) != "" {
				args = append(args, "--allowedTools", spec.AllowedTools)
			}
			if spec.MCPConfig != "" {
				args = append(args, "--mcp-config", spec.MCPConfig)
			}
		}
		for _, d := range spec.AddDirs {
			args = append(args, "--add-dir", d)
		}
		return args
	}
}

// BuildInteractiveArgs builds the CLI argument slice for launching an interactive
// TUI session inside a PTY with an initial prompt.
func BuildInteractiveArgs(providerID string, spec RunSpec) []string {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	model := strings.TrimSpace(spec.Model)
	effort := NormalizeEffort(pid, spec.Effort)
	switch pid {
	case IDOpenCode:
		args := []string{"--standalone", "--auto"}
		if strings.TrimSpace(spec.Prompt) != "" {
			args = append(args, "--prompt", spec.Prompt)
		}
		return args

	case IDAgy:
		args := []string{"--mode", "auto"}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
		for _, d := range spec.AddDirs {
			args = append(args, "--add-dir", d)
		}
		if strings.TrimSpace(spec.Prompt) != "" {
			args = append(args, "-i", spec.Prompt)
		}
		return args

	case IDCodex:
		var args []string
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+effort)
		}
		if strings.TrimSpace(spec.Prompt) != "" {
			args = append(args, "--", spec.Prompt)
		}
		return args

	case IDGemini:
		var args []string
		if model != "" {
			args = append(args, "-m", model)
		}
		if strings.TrimSpace(spec.Prompt) != "" {
			args = append(args, "-i", spec.Prompt)
		}
		return args

	default: // claude
		var args []string
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
		if strings.TrimSpace(spec.AllowedTools) != "" {
			args = append(args, "--allowedTools", spec.AllowedTools)
		}
		if spec.MCPConfig != "" {
			args = append(args, "--mcp-config", spec.MCPConfig)
		}
		for _, d := range spec.AddDirs {
			args = append(args, "--add-dir", d)
		}
		if strings.TrimSpace(spec.Prompt) != "" {
			args = append(args, "--", spec.Prompt)
		}
		return args
	}
}

// ExtractResultText extracts the human-readable final text from a provider's stdout.
func ExtractResultText(providerID, stdout string) string {
	text := strings.TrimSpace(stdout)
	if text == "" {
		return ""
	}
	var env struct {
		Result   string `json:"result"`
		Response string `json:"response"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal([]byte(text), &env); err == nil {
		if strings.TrimSpace(env.Result) != "" {
			return strings.TrimSpace(env.Result)
		}
		if strings.TrimSpace(env.Response) != "" {
			return strings.TrimSpace(env.Response)
		}
		if strings.TrimSpace(env.Text) != "" {
			return strings.TrimSpace(env.Text)
		}
	}
	// Handle NDJSON streams (e.g., opencode --format json)
	lines := strings.Split(text, "\n")
	var lastText string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var evt struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Part struct {
				Text string `json:"text"`
			} `json:"part"`
			Result string `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &evt); err == nil {
			if strings.TrimSpace(evt.Result) != "" {
				lastText = strings.TrimSpace(evt.Result)
			} else if strings.TrimSpace(evt.Part.Text) != "" {
				lastText = strings.TrimSpace(evt.Part.Text)
			} else if strings.TrimSpace(evt.Text) != "" {
				lastText = strings.TrimSpace(evt.Text)
			}
		}
	}
	if lastText != "" {
		return lastText
	}
	return text
}

// PermissionDenial describes a tool or command denied due to missing permissions.
type PermissionDenial struct {
	ToolName string `json:"tool_name"`
	Detail   string `json:"detail,omitempty"`
	Pattern  string `json:"pattern,omitempty"`
}

// ExtractPermissionDenials inspects a provider's stdout/stderr for structured
// permission_denials (e.g. Claude Code JSON output) or clear permission-denial messages.
func ExtractPermissionDenials(providerID, stdout, stderr string) []PermissionDenial {
	type rawDenial struct {
		ToolName  string         `json:"tool_name"`
		ToolUseID string         `json:"tool_use_id"`
		ToolInput map[string]any `json:"tool_input"`
	}
	type denialEnv struct {
		PermissionDenials []rawDenial `json:"permission_denials"`
	}

	var raw []rawDenial
	trimmed := strings.TrimSpace(stdout)
	if trimmed != "" {
		var env denialEnv
		if err := json.Unmarshal([]byte(trimmed), &env); err == nil && len(env.PermissionDenials) > 0 {
			raw = append(raw, env.PermissionDenials...)
		} else {
			for _, line := range strings.Split(trimmed, "\n") {
				line = strings.TrimSpace(line)
				if !strings.HasPrefix(line, "{") {
					continue
				}
				var lineEnv denialEnv
				if err := json.Unmarshal([]byte(line), &lineEnv); err == nil && len(lineEnv.PermissionDenials) > 0 {
					raw = append(raw, lineEnv.PermissionDenials...)
				}
			}
		}
	}

	var out []PermissionDenial
	seen := make(map[string]bool)
	for _, d := range raw {
		name := strings.TrimSpace(d.ToolName)
		if name == "" {
			continue
		}
		detail := ""
		pattern := name
		if name == "Bash" {
			if cmd, ok := d.ToolInput["command"].(string); ok && strings.TrimSpace(cmd) != "" {
				cmd = strings.TrimSpace(cmd)
				detail = truncate(cmd, 120)
				pattern = suggestBashPattern(cmd)
			}
		} else {
			for _, key := range []string{"file_path", "path", "url", "command"} {
				if v, ok := d.ToolInput[key].(string); ok && strings.TrimSpace(v) != "" {
					detail = truncate(strings.TrimSpace(v), 120)
					break
				}
			}
		}
		dedupKey := name + "\x00" + pattern + "\x00" + detail
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		out = append(out, PermissionDenial{
			ToolName: name,
			Detail:   detail,
			Pattern:  pattern,
		})
	}
	if len(out) > 0 {
		return out
	}

	// Fallback: check result text and stderr for clear permission-denial phrasing.
	phrases := []string{
		"haven't granted it yet",
		"permission to use",
		"requested permissions",
		"not allowed to use",
		"tool permission denied",
		"requires approval",
		"permission_denied",
		"denied permission",
		"don't have permission",
		"do not have permission",
		"lacks permission",
		"--allowedtools",
	}
	sources := []string{StripANSI(ExtractResultText(providerID, stdout)), StripANSI(stderr)}
	for _, src := range sources {
		for _, line := range strings.Split(src, "\n") {
			t := strings.TrimSpace(line)
			if t == "" {
				continue
			}
			low := strings.ToLower(t)
			// Skip kabanx's own echoed worker prompt instructions in interactive PTY output
			// (the prompt itself mentions "don't have permission" and "requested_tools=").
			if isEchoedWorkerPromptLine(low) {
				continue
			}
			for _, p := range phrases {
				if strings.Contains(low, p) {
					return []PermissionDenial{{Detail: truncate(t, 240)}}
				}
			}
		}
	}
	return nil
}

func isEchoedWorkerPromptLine(low string) bool {
	return strings.Contains(low, "claimed task ") ||
		strings.Contains(low, "call kanban_block(") ||
		strings.Contains(low, "requested_tools='") ||
		strings.Contains(low, "reason='permission needed:")
}

func suggestBashPattern(cmd string) string {
	// Take only the first command segment before common shell combinators.
	first := cmd
	for _, sep := range []string{"&&", "||", "|", ";", "\n"} {
		if idx := strings.Index(first, sep); idx >= 0 {
			first = first[:idx]
		}
	}
	fields := strings.Fields(first)
	// Skip leading KEY=VALUE env assignments.
	for len(fields) > 0 && strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "-") {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return "Bash"
	}
	tok0 := fields[0]
	if len(fields) >= 2 && !strings.HasPrefix(fields[1], "-") && !strings.Contains(fields[1], "/") && !strings.Contains(fields[1], "=") {
		return fmt.Sprintf("Bash(%s %s *)", tok0, fields[1])
	}
	return fmt.Sprintf("Bash(%s *)", tok0)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// ModelOption represents a selectable model for a provider.
type ModelOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func parseModelsOutput(raw string) []ModelOption {
	var out []ModelOption
	seen := make(map[string]bool)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(strings.ToLower(line), "fetching ") || strings.HasPrefix(strings.ToLower(line), "loading ") || strings.HasPrefix(line, "-") {
			continue
		}
		var id, label string
		if parts := strings.SplitN(line, "\t", 2); len(parts) == 2 {
			id = strings.TrimSpace(parts[0])
			label = strings.TrimSpace(parts[1])
		} else {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			id = fields[0]
			label = id
		}
		if id == "" || strings.Contains(id, " ") || seen[id] {
			continue
		}
		seen[id] = true
		if label == "" {
			label = id
		}
		out = append(out, ModelOption{ID: id, Label: label})
	}
	return out
}

// ListModels detects available models for the given provider.
// For agy/opencode it queries the CLI directly; for claude/codex/gemini it returns curated aliases.
func ListModels(providerID string) []ModelOption {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case IDClaude:
		return []ModelOption{
			{ID: "sonnet", Label: "Sonnet (latest alias)"},
			{ID: "opus", Label: "Opus (latest alias)"},
			{ID: "haiku", Label: "Haiku (latest alias)"},
			{ID: "claude-sonnet-4-5", Label: "Claude Sonnet 4.5"},
			{ID: "claude-opus-4-5", Label: "Claude Opus 4.5"},
		}
	case IDAgy, IDOpenCode:
		info, err := Resolve(providerID)
		if err != nil || !info.Found {
			return []ModelOption{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, info.Path, "models")
		out, err := cmd.Output()
		if err != nil {
			return []ModelOption{}
		}
		return parseModelsOutput(string(out))
	case IDGemini:
		return []ModelOption{
			{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro"},
			{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash"},
		}
	case IDCodex:
		return []ModelOption{
			{ID: "o3", Label: "o3"},
			{ID: "o4-mini", Label: "o4-mini"},
			{ID: "gpt-4.1", Label: "GPT-4.1"},
		}
	default:
		return []ModelOption{}
	}
}

// RegisterMCP registers the kabanx stdio MCP server with the given AI CLI.
func RegisterMCP(providerID, exePath, dbPath string) (string, error) {
	info, err := Resolve(providerID)
	if err != nil {
		return "", err
	}
	if !info.SupportsMCPReg {
		return "", fmt.Errorf("automatic MCP registration is not configured for %s", info.Name)
	}

	var args []string
	switch info.ID {
	case IDClaude:
		// Remove existing entry first (ignore error) so re-registering updates paths cleanly.
		_ = exec.Command(info.Path, "mcp", "remove", "--scope", "user", "kabanx").Run()
		args = []string{"mcp", "add", "--transport", "stdio", "--scope", "user", "kabanx", "--", exePath, "mcp", "--db", dbPath}
	case IDAgy:
		args = []string{"mcp", "add", "kabanx", "--", exePath, "mcp", "--db", dbPath}
	case IDOpenCode:
		args = []string{"mcp", "add", "--global", "kabanx", "--", exePath, "mcp", "--db", dbPath}
	default:
		return "", fmt.Errorf("unsupported provider for MCP registration: %s", info.ID)
	}

	cmd := exec.Command(info.Path, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("%s mcp add failed: %w: %s", info.Binary, err, msg)
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		out = fmt.Sprintf("Registered kabanx MCP server with %s", info.Name)
	}
	return out, nil
}
