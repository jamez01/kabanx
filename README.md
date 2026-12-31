# kabanx

**Cross-platform multi-repo AI work manager and Kanban board for AI coding agents.**

kabanx is a single-binary desktop application (built with Go and [Wails v2](https://wails.io/)) that orchestrates autonomous AI coding agents across multiple Git repositories. It pairs a Kanban board with isolated Git worktrees, an embedded PTY terminal, a built-in stdio MCP server, configurable tool permissions and prompts, and lightweight GitHub issue/PR synchronization.

## Key Features

- **Multi-Repo Kanban Dispatch** — Register multiple Git repositories and manage tasks across `triage`, `todo`, `ready`, `running`, `blocked`, `waiting`, `review`, `done`, `failed`, and `ignored` states. Concurrent workers run across different repositories (default max: 3, configurable) while keeping at most one active worker per repository.
- **Isolated Git Worktrees** — Every dispatched task runs inside its own persistent Git worktree (`$XDG_DATA_HOME/kabanx/worktrees` on Linux, `~/Library/Application Support/kabanx/worktrees` on macOS, `%LOCALAPPDATA%\kabanx\worktrees` on Windows; override via `KABANX_WORKTREE_DIR`) with clean diff inspection, commit, merge, and PR shipping controls. Marking a task `done` verifies there are no uncommitted changes, terminates active sessions, and cleans up the worktree.
- **Multi-Agent Support** — Works with **Claude Code** (`claude`), **OpenCode** (`opencode`), **Antigravity** (`agy`), **Codex CLI** (`codex`), and **Gemini CLI** (`gemini`). Toggle individual providers on/off, select a default agent, assign separate agents for Worker / Manager / Discovery roles, and override provider or reasoning effort per card.
- **Built-in MCP Server (`kabanx mcp`)** — Speaks JSON-RPC 2.0 over `stdio` (MCP protocol `2024-11-05`) with 16 `kanban_*` tools for project management, task CRUD, blocking/replying, messaging, diffs, logs, events, and branch merging.
- **Global MCP & Tool Permission Sync** — Manage custom MCP servers (`stdio`, `http`, `sse`) with per-role toggles (Worker, Manager, Discovery) and sync them to installed AI CLIs. Configure role-level allowed tools and approve agent permission requests in one click.
- **Prompt Configurator** — Customize appended role prompts for Worker, Manager, and Discovery agents while previewing core system prompts.
- **Embedded PTY Terminal** — Attach live to running agent sessions or open an interactive shell directly inside each task card's Terminal tab (powered by xterm.js).
- **Discovery & GitHub Close Sync** — Discover incomplete work from local workspaces, notes/docs directories, and GitHub via `gh`. Conditional `/notifications` polling with ETag / `If-Modified-Since` avoids burning rate limit, and linked closed/merged GitHub issues and PRs automatically close their corresponding cards (while keeping PR cards open if follow-up child tasks remain).
- **Zero-Node Frontend** — Plain HTML/CSS/JS embedded directly into the Go binary via `go:embed`.
- **Single-Instance & Crash Recovery** — Uses `gofrs/flock` to prevent duplicate desktop instances and automatically recovers orphaned `running` tasks on startup.

## Quick Start

### Prerequisites

- **Go** `1.26.0+`
- At least one installed AI CLI: `claude`, `opencode`, `agy`, `codex`, or `gemini`
- **Git** (with worktree support)
- **GitHub CLI (`gh`)** (optional, required for GitHub sync, polling, and PR creation)
- On Linux: `libgtk-3-dev` and `libwebkit2gtk-4.1-dev`

### Build & Run

```bash
git clone https://github.com/jamez01/kabanx.git
cd kabanx

# Run tests and static checks
make test
make vet

# Build desktop binary
make build-linux    # Linux (outputs ./kabanx)
make build-macos    # macOS universal (requires Wails CLI)
make build-windows  # Windows amd64 (requires Wails CLI)

# Launch the desktop app
./kabanx
```

### Prebuilt Releases & macOS Gatekeeper

Prebuilt archives for Linux (`amd64`), macOS (`universal`), and Windows (`amd64`) are published on the [GitHub Releases](https://github.com/jamez01/kabanx/releases) page with SHA-256 checksums.

The macOS `.app` bundle is **ad-hoc signed** (not notarized with a paid Apple Developer account). On first launch, macOS Gatekeeper may show a warning:

- **Option 1:** Right-click `kabanx.app` → **Open** → **Open**.
- **Option 2:** Remove the quarantine attribute in Terminal:

  ```bash
  xattr -cr /Applications/kabanx.app
  ```

### CLI Usage

```bash
# Launch desktop app with custom database path and concurrency limit
./kabanx --db /path/to/kabanx.db --max-workers 4

# Run the built-in stdio MCP server (used by AI CLIs)
./kabanx mcp [--db /path/to/kabanx.db]

# Install OS login autostart entry
./kabanx install-autostart
```

## Documentation

| Guide | Description |
| --- | --- |
| [Architecture](docs/architecture.md) | System overview, package layout, SQLite schema, dispatch loop, worktrees, and embedded PTY |
| [Configuration & Settings](docs/configuration.md) | Paths, environment variables, tabbed settings, tool permissions, prompt configurator, and autostart |
| [MCP Reference](docs/mcp-reference.md) | Built-in `kabanx mcp` server protocol, all 16 tools, and CLI registration/sync behavior |
| [Providers & Agents](docs/providers-and-agents.md) | Supported AI CLIs, binary discovery, effort levels, model detection, and per-card overrides |
| [GitHub Sync & Discovery](docs/github-sync.md) | Discovery scanner, ETag-based polling, auto-closing linked issues/PRs, and PR shipping |
| [Development](docs/development.md) | Building, cross-platform vetting, running tests, and frontend conventions |
| [Contributing](CONTRIBUTING.md) | Branch workflow, coding guidelines, and PR expectations |

## License

Licensed under the [MIT License](LICENSE.MD).
