package mcp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"kabanx/internal/store"
)

func TestMCPServerEndToEnd(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "mcp.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer s.Close()

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kanban_project_create","arguments":{"name":"Alpha","repo_path":"/tmp/alpha"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kanban_project_update","arguments":{"slug":"alpha","allowed_tools":"Read,Edit,Bash(go test *)"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kanban_projects","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"kanban_create","arguments":{"project_slug":"alpha","title":"Build CLI","body":"Add flags","status":"ready","priority":1}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"kanban_create","arguments":{"project_slug":"alpha","title":"build cli!","body":"Duplicate from another source","status":"triage","priority":2}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"kanban_events","arguments":{"limit":10}}}`,
	}

	in := strings.NewReader(strings.Join(requests, "\n") + "\n")
	var out, errBuf bytes.Buffer
	srv := NewServer(s, &errBuf)
	if err := srv.Serve(in, &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("expected 8 JSON-RPC responses (no response for notification), got %d:\n%s", len(lines), out.String())
	}

	var listResp struct {
		Result struct {
			Tools []toolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 18 {
		t.Fatalf("expected 18 MCP tools, got %d", len(listResp.Result.Tools))
	}

	p, err := s.GetProject("alpha")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if p.AllowedTools != "Read,Edit,Bash(go test *)" {
		t.Fatalf("expected updated allowed_tools, got %s", p.AllowedTools)
	}

	tasks, err := s.ListTasks("alpha", "ready")
	if err != nil || len(tasks) != 1 || tasks[0].Title != "Build CLI" {
		t.Fatalf("expected created task in DB, got %+v %v", tasks, err)
	}

	// Test kanban_star and kanban_unstar
	taskID := tasks[0].ID
	res, isErr := srv.callTool("kanban_star", json.RawMessage(`{"task_id":"`+taskID+`"}`))
	if isErr {
		t.Fatalf("kanban_star failed: %+v", res)
	}
	got, err := s.GetTask(taskID)
	if err != nil || !got.Starred {
		t.Fatalf("expected task to be starred, got %+v %v", got, err)
	}
	res, isErr = srv.callTool("kanban_unstar", json.RawMessage(`{"task_id":"`+taskID+`"}`))
	if isErr {
		t.Fatalf("kanban_unstar failed: %+v", res)
	}
	got, err = s.GetTask(taskID)
	if err != nil || got.Starred {
		t.Fatalf("expected task to be unstarred, got %+v %v", got, err)
	}
}
