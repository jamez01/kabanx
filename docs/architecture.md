# Architecture

kabanx is a single-binary desktop application that embeds its web UI inside a Go backend built on [Wails v2](https://wails.io/). Both the desktop app and the headless `kabanx mcp` stdio server share the same SQLite database (with WAL mode enabled), allowing external AI CLIs to read and update the board concurrently with the UI.

## High-Level Overview

```mermaid
flowchart TD
    UI["Embedded Web UI (frontend/dist, xterm.js)"] <-->|Wails RPC & Events| App["App (app.go)"]
    App --> Engine["Dispatch Engine (internal/engine)"]
    App --> Term["PTY Manager (internal/term)"]
    App --> Store["SQLite Store (internal/store)"]
    Engine --> Provider["AI Provider Layer (internal/provider)"]
    Engine --> Git["Git Worktrees (internal/gitutil)"]
    Engine --> GH["GitHub Poller & Discovery"]
    Engine --> Term
    Engine --> Notify["OS Notifications (internal/notify)"]
    CLI["AI Coding CLIs (claude, opencode, agy, codex, gemini)"] -->|stdio JSON-RPC| MCP["MCP Server (internal/mcp)"]
    MCP --> Store
    MCP --> Git
```

## Package Layout

| Path | Responsibility |
| --- | --- |
| `main.go` | Subcommand routing (`mcp`, `install-autostart`), CLI flags (`--db`, `--max-workers`), single-instance lock (`gofrs/flock`), SQLite open, Wails window bootstrap |
| `app.go` | Wails-bound `App` methods exposed to the frontend (board snapshots, projects, tasks, diffs, logs, merge/commit/PR, discovery, terminals, AI/MCP/permission/prompt settings, AI brief) |
| `frontend/dist/` | Static HTML/CSS/JS UI embedded via `//go:embed all:frontend/dist` (includes vendored `xterm.min.js`, `addon-fit.min.js`, `xterm.css`, and `SymbolsNerdFontMono-Regular.ttf`) |
| `internal/store/` | Pure-Go SQLite persistence (`modernc.org/sqlite`), schema migrations, projects, tasks, messages, events, and JSON-backed settings |
| `internal/engine/` | Background dispatch loop (10s tick + immediate wake channel), orphan recovery, worker lifecycle, session reaping, discovery runner, and conditional GitHub poller |
| `internal/mcp/` | Built-in `stdio` JSON-RPC 2.0 MCP server exposing 16 `kanban_*` tools |
| `internal/provider/` | Multi-CLI detection, resolution with enable/disable policy, headless/interactive arg builders, model listing, permission-denial parsing, and global MCP config sync |
| `internal/gitutil/` | Worktree creation/removal, uncommitted-change checks, base-branch detection, ahead-commit counts, diff generation, commit-all, branch merge, and `gh` PR creation |
| `internal/term/` | Cross-platform PTY session manager supporting both `shell` and `agent` roles per task (`pty_unix.go`, `pty_windows.go`) |
| `internal/paths/` | OS-standard data/logs/worktree path resolution, legacy `ckb` DB fallback, and OS terminal/editor launchers |
| `internal/autostart/` | Platform-specific login autostart installation (Linux, macOS, Windows) |
| `internal/notify/` | Desktop notifications via `github.com/gen2brain/beeep` |

## Database Schema & Concurrency

The database uses `modernc.org/sqlite` (no CGO required) configured with:

- `PRAGMA journal_mode = WAL;`
- `PRAGMA busy_timeout = 5000;`
- `PRAGMA foreign_keys = ON;`

Connection pooling is kept modest (`SetMaxOpenConns(4)`, `SetMaxIdleConns(2)`). The store exposes `DataVersion()` (`PRAGMA data_version;`) so the engine can detect commits made by external `kabanx mcp` processes and refresh the UI.

### Core Tables

- **`projects`** — Registered Git repositories keyed by `slug` (`name`, unique `repo_path`, `base_branch`, `allowed_tools`, `active`, `created_at`).
- **`tasks`** — Kanban cards keyed by `id` (e.g., `t_ab12cd`), linked to `projects(slug)` with `ON DELETE CASCADE` and optional self-referencing `parent_id` with `ON DELETE SET NULL`.
  - Allowed statuses: `triage`, `todo`, `ready`, `running`, `blocked`, `waiting`, `review`, `done`, `failed`, `ignored`.
  - Stores `priority`, `assignee`, `worktree_path`, `branch`, `pr_url`, `extra_allowed_tools`, `requested_tools`, `agent_provider`, `agent_effort`, `summary`, `blocked_reason`, `attempts`, `max_attempts`, `created_at`, `updated_at`.
- **`task_messages`** — Chronological conversation thread (`user`, `manager`, `worker`) per task.
- **`events`** — Audit log of board transitions, triage decisions, and lifecycle events.
- **`settings`** — Key-value JSON store for `discovery_config`, `github_sync_state`, `ai_config`, `global_tool_permissions`, `mcp_config`, and `prompt_config`.

## Task Lifecycle & Dispatch Engine

1. **Single-instance lock:** On startup, the desktop app acquires `dispatch.lock` adjacent to the SQLite database using `gofrs/flock`. If another instance holds the lock, it exits immediately.
2. **Orphan recovery:** On `Engine.Start`, any tasks left in `running` status from a previous crash or restart are recovered automatically.
3. **Background loop:** Every 10 seconds (or immediately when woken via `TriggerTick()`), the engine checks for board changes, reaps sessions for tasks marked `done` externally via MCP, checks scheduled discovery/sync, and dispatches eligible `ready` tasks.
4. **Concurrency rules:** Up to `max_workers` (default `3`, configurable at runtime) workers may run simultaneously across *different* repositories, while ensuring at most one active task runs per repository.
5. **Worktree isolation:** Each task gets an isolated Git worktree at `<WorktreesDir>/<project-slug>/<task-id>` (platform-standard persistent data dir, or `KABANX_WORKTREE_DIR`). Legacy worktrees under `<TempDir>/kabanx-wt` are scanned and migrated automatically on startup.
6. **Child task promotion:** When a parent task moves to `done` (via UI or `kanban_merge` / `kanban_update`), blocked/waiting child `todo` tasks are automatically promoted.
7. **Done safety check:** Marking a task `done` inspects its worktree for uncommitted changes. If dirty, the transition is refused until changes are committed. When clean, active worker/terminal sessions are stopped and the worktree is removed.

## Embedded Terminals (PTY)

`internal/term.Manager` manages PTY sessions per `(taskID, role)` where `role` is either the task's shell or `agent` (`term.RoleAgent`).

- **Attach or launch:** Opening the Agent terminal attaches to an already-running agent PTY session if present; otherwise it launches the resolved AI CLI interactively in the task's worktree with an initial prompt instructing it to call `kanban_show`.
- **Cleanup:** Closing the app (`shutdown`), marking a task `done`, or merging a task terminates its associated terminal and worker sessions.

## Single-Binary UI Embedding

The desktop app uses Wails v2 with:

- Default window size: `1440×900` (minimum `960×640`)
- Background color: `#0d1117`
- Embedded assets: `//go:embed all:frontend/dist`
- Events pushed to the UI include `board:updated` and `engine:status` (plus terminal stream events).
