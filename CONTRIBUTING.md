# Contributing to kabanx

Thank you for your interest in contributing to **kabanx**!

## Development Setup

### Prerequisites

- **Go** `1.26.0` or newer
- **Wails v2** CLI (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`) for desktop packaging (macOS/Windows builds)
- **Linux system deps** (for desktop builds on Linux): `libgtk-3-dev` and `libwebkit2gtk-4.1-dev`
- At least one supported AI CLI (`claude`, `opencode`, `agy`, `codex`, or `gemini`) for end-to-end agent testing
- **GitHub CLI (`gh`)** (optional) for GitHub discovery, polling, and PR creation

### Local Verification

```bash
# Run all unit tests
make test

# Vet across Linux, macOS (arm64), and Windows (amd64)
make vet

# Build the Linux desktop binary
make build-linux
```

See [docs/development.md](docs/development.md) for more details on the repository layout, build targets, and testing conventions.

## Branch & Pull Request Workflow

1. Fork the repository and create a feature branch from `main`.
   Use clear prefixes: `feat/`, `fix/`, `refactor/`, `test/`, `docs/`, or `chore/`.
2. Keep changes focused and minimal. Do not mix unrelated refactors or formatting changes into a single PR.
3. Add or update unit tests for new behavior (especially in `internal/store`, `internal/engine`, `internal/mcp`, `internal/provider`, `internal/gitutil`, and `internal/paths`).
4. Run `make test` and `make vet` before opening a pull request.
5. Write concise Conventional Commit messages (e.g., `feat: add provider toggle`, `fix: clean up task worktree on merge`).
6. Open a pull request against `main` describing:
   - What changed and why
   - How it was tested
   - Any cross-platform or compatibility notes

## Code Guidelines

- **Go backend:** Keep packages cohesive and avoid cross-platform regressions (`make vet` checks darwin and windows targets for `internal/...`).
- **Frontend:** The UI lives in `frontend/dist/` as dependency-free HTML/CSS/JS embedded directly into the Go binary via `//go:embed all:frontend/dist`. No Node build step is required.
- **MCP stdout safety:** Never write logs to `stdout` inside `kabanx mcp`; `stdout` is strictly reserved for JSON-RPC messages. Write diagnostics to `stderr`.
- **Database safety:** Keep SQLite migrations additive and backward-compatible. Always respect `PRAGMA foreign_keys = ON`, WAL mode, and `busy_timeout`.
- **Single-instance safety:** Do not bypass the `gofrs/flock` dispatch lock when running the desktop app.

## Reporting Issues

When opening an issue, please include:
- OS and Go version
- How `kabanx` was built/launched
- Relevant AI provider CLI and version
- Logs from the kabanx logs directory (see [docs/configuration.md](docs/configuration.md#paths--environment-variables))
