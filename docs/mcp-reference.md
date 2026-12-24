# MCP Reference

kabanx ships with a built-in **Model Context Protocol (MCP)** server over `stdio`, allowing AI coding CLIs (and your own interactive sessions) to inspect and mutate the Kanban board directly.

## Running the Server

```bash
kabanx mcp [--db /path/to/kabanx.db]
```

- **Protocol:** JSON-RPC 2.0 over newline-delimited `stdio`
- **MCP Protocol Version:** `2024-11-05`
- **Server Info:** `{"name": "kabanx", "version": "0.1.0"}`
- **Supported Methods:** `initialize`, `ping`, `tools/list`, `tools/call`
- **Logging:** Strictly written to `stderr`; `stdout` is reserved exclusively for JSON-RPC responses.

## Tool Catalog (16 Tools)

### Projects

| Tool | Required Args | Optional Args | Description |
| --- | --- | --- | --- |
| `kanban_projects` | — | — | List all registered repositories (`slug`, `name`, `repo_path`, `base_branch`, `allowed_tools`, `active`). |
| `kanban_project_create` | `repo_path` | `name`, `slug`, `base_branch`, `allowed_tools`, `active` | Register a Git repository. Auto-detects `base_branch` if omitted. |
| `kanban_project_update` | `slug` | `name`, `base_branch`, `allowed_tools`, `active` | Update a registered repository's settings. |
| `kanban_project_delete` | `slug` | — | Delete a project and cascade-delete its tasks from kabanx (does not delete files on disk). |

### Tasks

| Tool | Required Args | Optional Args | Description |
| --- | --- | --- | --- |
| `kanban_list` | — | `project_slug`, `status` | List tasks across one or all projects, optionally filtered by status. |
| `kanban_show` | `task_id` | — | Return full task detail: project metadata, parent title/summary, child statuses, `task_messages` thread, and recent events. |
| `kanban_create` | `project_slug`, `title`, `body` | `status`, `assignee`, `parent_id`, `priority` | Create a task or parent/child task. Includes a normalized-title deduplication guard against open tasks (same project, or any project when normalized title length is ≥ 16 chars). |
| `kanban_update` | `task_id` | `status`, `title`, `body`, `assignee`, `priority`, `summary` | Update task fields or status. Moving to `done` checks that the worktree has no uncommitted changes, removes the worktree, and promotes eligible child tasks. |
| `kanban_block` | `task_id`, `reason` | `requested_tools` | Move a task to `blocked` with a question, blocker reason, or comma-separated tool permission request for one-click approval. |
| `kanban_reply` | `task_id`, `reply` | — | Reply to a blocked or failed task, clear `blocked_reason`, move it back to `ready`, and emit an unblocked event. |
| `kanban_message` | `task_id`, `body` | `author` | Append a message to a task's thread (`user`, `manager`, `worker`; default `user`) without changing status. |
| `kanban_delete` | `task_id` | — | Delete a task by ID. |

### Events, Diff, Log & Merge

| Tool | Required Args | Optional Args | Description |
| --- | --- | --- | --- |
| `kanban_events` | — | `limit` | List recent board events and manager `triage_decision` entries (default limit: `100`). |
| `kanban_diff` | `task_id` | — | Inspect the Git diff for a task's worktree against its project's `base_branch`. |
| `kanban_log` | `task_id` | — | Read the latest worker attempt log (`<task-id>-attempt-*.log`) for a task. |
| `kanban_merge` | `task_id` | — | Merge a task's branch into `base_branch`, remove its worktree, mark the task `done`, and promote child `todo` tasks. |

## CLI Registration & Global Sync

kabanx adapts to how each AI CLI consumes MCP configuration:

| Provider | Strategy | Config Location / Registration | Role Isolation |
| --- | --- | --- | --- |
| **Claude Code** (`claude`) | `per-run-flag` | Per-run temporary `--mcp-config` JSON | Exact per-role isolation (zero global file mutation) |
| **OpenCode** (`opencode`) | `global-file` | `$XDG_CONFIG_HOME/opencode/opencode.json` (or `~/.config/opencode/opencode.json`; `%APPDATA%\opencode\opencode.json` on Windows) | Shared across roles |
| **Antigravity** (`agy`) | `cli-reg` | Registered via `agy mcp add` (`~/.gemini/antigravity/mcp_config.json`) | Shared across roles |
| **Codex CLI** (`codex`) | `global-file` | Managed TOML block (`# BEGIN/END KABANX MANAGED MCP SERVERS`) in `~/.codex/config.toml` | Shared across roles |
| **Gemini CLI** (`gemini`) | `global-file` | `mcpServers` in `~/.gemini/settings.json` | Shared across roles |

When custom MCP servers have differing Worker / Manager / Discovery toggles, kabanx flags a role-toggle conflict (`HasMCPToggleConflict`) to warn you that global-file CLIs share a single configuration across roles.

### Manual Registration

You can register `kabanx mcp` from the Settings UI or directly via CLI:

```bash
# Claude Code
claude mcp add --transport stdio --scope user kabanx -- /path/to/kabanx mcp --db /path/to/kabanx.db

# Antigravity
agy mcp add kabanx -- /path/to/kabanx mcp --db /path/to/kabanx.db

# OpenCode
opencode mcp add --global kabanx -- /path/to/kabanx mcp --db /path/to/kabanx.db
```
