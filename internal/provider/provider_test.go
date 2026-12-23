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
}
