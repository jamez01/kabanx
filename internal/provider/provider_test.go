package provider

import (
	"slices"
	"testing"
)

func TestBuildArgs(t *testing.T) {
	cArgs := BuildArgs(IDClaude, RunSpec{
		Prompt:       "hi",
		AllowedTools: "Read,Edit",
		MCPConfig:    "/tmp/mcp.json",
		MaxTurns:     10,
	})
	if !slices.Contains(cArgs, "--mcp-config") || !slices.Contains(cArgs, "--allowedTools") {
		t.Fatalf("expected claude MCP flags, got %v", cArgs)
	}

	ocArgs := BuildArgs(IDOpenCode, RunSpec{Prompt: "hi", Model: "anthropic/claude-sonnet-4"})
	if ocArgs[0] != "run" || !slices.Contains(ocArgs, "--standalone") || !slices.Contains(ocArgs, "--model") {
		t.Fatalf("unexpected opencode args: %v", ocArgs)
	}

	agyArgs := BuildArgs(IDAgy, RunSpec{Prompt: "hi", AddDirs: []string{"/tmp/docs"}})
	if !slices.Contains(agyArgs, "-p") || !slices.Contains(agyArgs, "--mode") || !slices.Contains(agyArgs, "--add-dir") {
		t.Fatalf("unexpected agy args: %v", agyArgs)
	}
}

func TestExtractResultText(t *testing.T) {
	if got := ExtractResultText(IDClaude, `{"result":"done ok"}`); got != "done ok" {
		t.Fatalf("expected 'done ok', got %q", got)
	}
	ndjson := "{\"type\":\"step\"}\n{\"type\":\"text\",\"part\":{\"text\":\"final answer\"}}\n"
	if got := ExtractResultText(IDOpenCode, ndjson); got != "final answer" {
		t.Fatalf("expected 'final answer', got %q", got)
	}
}

func TestParseModelsOutput(t *testing.T) {
	raw := "Fetching available models...\ngemini-4-neon-medium\tGemini Neon (Medium)\nclaude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n"
	got := parseModelsOutput(raw)
	if len(got) != 2 {
		t.Fatalf("expected 2 models, got %d: %+v", len(got), got)
	}
	if got[0].ID != "gemini-4-neon-medium" || got[0].Label != "Gemini Neon (Medium)" {
		t.Fatalf("unexpected first model: %+v", got[0])
	}

	rawOC := "anthropic/claude-sonnet-4\nopenai/gpt-4.1\n"
	gotOC := parseModelsOutput(rawOC)
	if len(gotOC) != 2 || gotOC[0].ID != "anthropic/claude-sonnet-4" {
		t.Fatalf("unexpected opencode models: %+v", gotOC)
	}
}

func TestExtractPermissionDenials(t *testing.T) {
	claudeJSON := `{
		"result": "I need permission to run gh pr view.",
		"permission_denials": [
			{"tool_name": "Bash", "tool_input": {"command": "gh pr view 42 --json title"}},
			{"tool_name": "Bash", "tool_input": {"command": "gh pr view 42 --json title"}},
			{"tool_name": "WebFetch", "tool_input": {"url": "https://example.com/docs"}}
		]
	}`
	got := ExtractPermissionDenials(IDClaude, claudeJSON, "")
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated denials, got %d: %+v", len(got), got)
	}
	if got[0].Pattern != "Bash(gh pr *)" {
		t.Fatalf("expected Bash(gh pr *), got %q", got[0].Pattern)
	}
	if got[1].Pattern != "WebFetch" {
		t.Fatalf("expected WebFetch, got %q", got[1].Pattern)
	}

	// Text fallback
	fallback := ExtractPermissionDenials(IDClaude, `{"result":"This command requires approval."}`, "")
	if len(fallback) != 1 || fallback[0].Detail == "" {
		t.Fatalf("expected fallback denial, got %+v", fallback)
	}

	// Normal clean output
	none := ExtractPermissionDenials(IDClaude, `{"result":"All tests passed."}`, "")
	if len(none) != 0 {
		t.Fatalf("expected no denials, got %+v", none)
	}

	// ANSI-wrapped PTY output (e.g. interactive Claude Code) should yield clean text without escapes.
	ptyOut := "\x1b7\x1b[r\x1b8\x1b[?25h\x1b]0;Claude Code\x07\x1b[38;2;215;119;87mClaude\x1b[0m\rThis command requires approval.\r\n"
	ptyDenials := ExtractPermissionDenials(IDClaude, ptyOut, "")
	if len(ptyDenials) != 1 {
		t.Fatalf("expected 1 PTY fallback denial, got %+v", ptyDenials)
	}
	if ptyDenials[0].Detail != "This command requires approval." {
		t.Fatalf("expected clean denial detail, got %q", ptyDenials[0].Detail)
	}

	// Echoed interactive startup banner containing kabanx's own worker prompt must NOT trigger a false positive.
	echoed := `Claude Code v2.1.358 Sonnet 5.6 · Claude Max /tmp/kabanx-wt/bl-terraform-infrastructure/t_51f66f> Claimed task t_51f66f in project bl-terraform-infrastructure. If a tool or command fails because you don't have permission (denied/not allowed), call kanban_block('t_51f66f', reason='Permission needed: <exact tool/command and why>', requested_tools='<comma-separated tool patterns>') and exit.`
	if got := ExtractPermissionDenials(IDClaude, echoed, ""); len(got) != 0 {
		t.Fatalf("expected no denial from echoed worker prompt, got %+v", got)
	}
}

func TestStripANSI(t *testing.T) {
	raw := "\x1b7\x1b[r\x1b8\x1b[?25h\x1b[?2004h\x1b[<u\x1b[>5u\x1b[>4;2m\x1b]0;Claude Code\x07\x1b]9;4;0;\x07\x1b[?1049h\x1b[2J\x1b[H\x1b]8;;\x07\x1b[38;2;215;119;87m▐\x1b[48;2;0;0;0mHello\x1b[12G\x1b[0;1m World\r\nLine 2\rOverwritten"
	got := StripANSI(raw)
	want := "▐Hello World\nLine 2\nOverwritten"
	if got != want {
		t.Fatalf("StripANSI mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestEffortArgsAndNormalize(t *testing.T) {
	if got := NormalizeEffort(IDClaude, "High"); got != "high" {
		t.Fatalf("expected high, got %q", got)
	}
	if got := NormalizeEffort(IDOpenCode, "high"); got != "" {
		t.Fatalf("expected empty for opencode, got %q", got)
	}
	if got := NormalizeEffort(IDAgy, "bogus"); got != "" {
		t.Fatalf("expected empty for bogus effort, got %q", got)
	}

	cArgs := BuildArgs(IDClaude, RunSpec{Prompt: "hi", Effort: "xhigh"})
	if !slices.Contains(cArgs, "--effort") || !slices.Contains(cArgs, "xhigh") {
		t.Fatalf("expected claude --effort xhigh, got %v", cArgs)
	}
	ciArgs := BuildInteractiveArgs(IDAgy, RunSpec{Prompt: "hi", Effort: "medium"})
	if !slices.Contains(ciArgs, "--effort") || !slices.Contains(ciArgs, "medium") {
		t.Fatalf("expected agy interactive --effort medium, got %v", ciArgs)
	}
	cxArgs := BuildArgs(IDCodex, RunSpec{Prompt: "hi", Effort: "low"})
	if !slices.Contains(cxArgs, "model_reasoning_effort=low") {
		t.Fatalf("expected codex reasoning effort config, got %v", cxArgs)
	}
	ocArgs := BuildArgs(IDOpenCode, RunSpec{Prompt: "hi", Effort: "high"})
	if slices.Contains(ocArgs, "--effort") {
		t.Fatalf("did not expect --effort for opencode, got %v", ocArgs)
	}
}

func TestResolveFromListPolicy(t *testing.T) {
	all := []ProviderInfo{
		{ID: IDClaude, Name: "Claude Code", Binary: "claude", Found: true},
		{ID: IDOpenCode, Name: "OpenCode", Binary: "opencode", Found: true},
		{ID: IDAgy, Name: "Antigravity", Binary: "agy", Found: true},
		{ID: IDCodex, Name: "Codex CLI", Binary: "codex", Found: false},
	}

	// Uses configured default when no card override is set.
	got, err := resolveFromList(all, "", IDAgy, nil)
	if err != nil || got.ID != IDAgy {
		t.Fatalf("expected agy default, got %+v err=%v", got, err)
	}

	// Skips disabled default and picks next enabled installed provider.
	got, err = resolveFromList(all, "", IDClaude, map[string]bool{IDClaude: true})
	if err != nil || got.ID != IDOpenCode {
		t.Fatalf("expected opencode fallback when claude disabled, got %+v err=%v", got, err)
	}

	// Explicit card override to a disabled provider fails loudly.
	if _, err := resolveFromList(all, IDClaude, IDAgy, map[string]bool{IDClaude: true}); err == nil {
		t.Fatalf("expected error for explicit disabled provider")
	}

	// Explicit card override to an uninstalled provider fails loudly.
	if _, err := resolveFromList(all, IDCodex, IDAgy, nil); err == nil {
		t.Fatalf("expected error for explicit uninstalled provider")
	}

	// Explicit card override succeeds when installed and enabled.
	got, err = resolveFromList(all, IDOpenCode, IDAgy, nil)
	if err != nil || got.ID != IDOpenCode {
		t.Fatalf("expected opencode override, got %+v err=%v", got, err)
	}
}
