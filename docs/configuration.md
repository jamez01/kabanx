# Configuration & Settings

kabanx stores all configuration in the SQLite `settings` table and provides a tabbed Settings UI inside the desktop app.

## Paths & Environment Variables

| Item | Resolution Order / Default |
| --- | --- |
| **SQLite Database** | 1. `--db` CLI flag<br>2. `KABANX_DB` environment variable<br>3. `CKB_DB` legacy environment variable<br>4. `<UserConfigDir>/kabanx/kabanx.db` (falls back to legacy `<UserConfigDir>/ckb/ckb.db` if the new DB does not exist yet) |
| **Dispatch Lock** | `dispatch.lock` in the same directory as the SQLite database |
| **Worker & Discovery Logs** | `<UserCacheDir>/kabanx/logs` (falls back to `<TempDir>/kabanx/logs`) |
| **Task Worktrees** | 1. `KABANX_WORKTREE_DIR` environment variable<br>2. Platform data dir: `$XDG_DATA_HOME/kabanx/worktrees` (Linux, default `~/.local/share/kabanx/worktrees`), `~/Library/Application Support/kabanx/worktrees` (macOS), `%LOCALAPPDATA%\kabanx\worktrees` (Windows)<br>3. Fallback: `~/.kabanx/worktrees` → `<TempDir>/kabanx-wt`<br>Legacy worktrees in `<TempDir>/kabanx-wt` are scanned and migrated automatically on startup. |

Worker attempt logs follow the naming pattern `<task-id>-attempt-*.log` inside the logs directory.

## CLI Flags & Subcommands

```bash
# Start the desktop application
kabanx [--db <path>] [--max-workers <n>]   # default max-workers: 3

# Run the stdio MCP server (logs go strictly to stderr)
kabanx mcp [--db <path>]

# Install OS login autostart entry
kabanx install-autostart
```

## Settings Sections

### AI Agents (`ai_config`)

Controls which AI CLIs are enabled and which provider handles each role:

- `worker_provider` — Default provider ID (`claude`, `opencode`, `agy`, `codex`, or `gemini`; default: `claude`).
- `worker_model` — Optional default model override for the default worker provider.
- `manager_provider` — Optional provider override for manager/triage runs (empty = same as `worker_provider`).
- `discover_provider` — Optional provider override for discovery runs (empty = same as `worker_provider`).
- `disabled_providers` — Array of provider IDs toggled off by the user. The active `worker_provider` is automatically prevented from being disabled.

See [Providers & Agents](providers-and-agents.md) for full provider details and per-card overrides.

### Global Tool Permissions (`global_tool_permissions`)

Defines the baseline comma-separated `--allowedTools` list for each agent role:

| Role | Default Allowed Tools |
| --- | --- |
| **Worker** | `Read,Edit,Write,Grep,Glob,mcp__kabanx__*,Bash(git status *),Bash(git diff *),Bash(git log *),Bash(git branch *)` |
| **Manager** | `mcp__kabanx__*,Read,Bash(git status *),Bash(git log *)` |
| **Discovery** | `Read,Grep,Glob,mcp__kabanx__*,Bash(git log *),Bash(git status *),Bash(git branch *),Bash(git remote *)` |

Effective permissions for a run combine global role permissions with project-level `allowed_tools` and task-level `extra_allowed_tools`. When an agent hits a permission denial, `kabanx` can parse the denied tool/command (suggesting safe Bash patterns like `Bash(gh pr view *)`) and let you approve it in one click from the blocked task card.

### Global MCP Servers (`mcp_config`)

Manages the built-in `kabanx` MCP server plus custom external MCP servers:

- **Built-in `kabanx` server** — Always present and always enabled for Worker, Manager, and Discovery roles (cannot be disabled or removed).
- **Custom servers** — Identified by a unique lowercase slug matching `^[a-z0-9][a-z0-9_-]*$`.
  - **Transports:** `stdio` (requires `command`; supports `args`, `env`), `http` (requires `http://` or `https://` URL; supports `headers`), or `sse` (requires `http://` or `https://` URL; supports `headers`).
  - **Role toggles:** `enabled_worker`, `enabled_manager`, and `enabled_discovery`.

When saved, kabanx persists the config and immediately syncs it to installed non-flag AI CLIs. See [MCP Reference](mcp-reference.md#cli-registration--global-sync) for exact file paths and per-role conflict notes.

### Prompt Configurator (`prompt_config`)

Allows customizing instructions appended to the core system prompt for each role:

- **`worker`** — Default: keep changes minimal and focused, run relevant tests/checks before review, and leave a concise handoff summary.
- **`manager`** — Default: prioritize critical-path/P1/P2 tasks, break large triage items into small testable child tasks, keep max 1 active task per repo.
- **`discovery`** — Default: focus on high-signal incomplete items belonging to the user and merge duplicate references into a single card with source links.

Intentionally cleared custom prompt strings are preserved once saved. The desktop UI also provides a preview of each role's core prompt (`GetCorePromptPreview`).

### Discovery & GitHub Sync (`discovery_config`)

- `workspace_dirs` — Local workspace directories to scan for repositories.
- `docs_dirs` — Local docs/notes directories to scan for incomplete work items.
- `include_github` — Enable GitHub issue/PR discovery and background polling via `gh` (default: `true`).
- `include_claude_md` — Include `CLAUDE.md` files during discovery (default: `true`).
- `prompt` — Optional custom discovery prompt addendum.
- `default_status` — Initial status for discovered cards (`triage` or `ready`; default: `triage`).
- `schedule_mode` — `"off"`, `"1h"`, `"4h"`, or `"daily"` (default: `"off"`).
- `schedule_quick_gh` — When scheduled, run Quick GitHub Sync (`true`) instead of full discovery (`false`).
- `auto_triage` — Keep triage cards for manual review when `false` (default).

## Autostart

To launch kabanx automatically on login:

```bash
kabanx install-autostart
```

You can also trigger this from the desktop UI's Diagnostics / Settings panel.
