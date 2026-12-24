# Development

## Prerequisites

- **Go** `1.26.0+`
- **Wails v2 CLI** (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`) for `build-macos` and `build-windows`
- **Linux desktop build libs:** `libgtk-3-dev`, `libwebkit2gtk-4.1-dev`
- **No Node.js required:** The frontend in `frontend/dist/` is plain HTML/CSS/JS with vendored xterm.js assets and is embedded directly into the Go binary.

## Makefile Targets

```bash
make test           # go test -v ./...
make vet            # go vet ./... plus darwin/arm64 and windows/amd64 CGO_ENABLED=0 vet on ./internal/...
make build-linux    # go build -tags "desktop,production,webkit2_41" -o kabanx .
make build-macos    # wails build -platform darwin/universal
make build-windows  # wails build -platform windows/amd64
make clean          # remove kabanx binary, kabanx.exe, and build/bin
```

## Testing

Unit tests live alongside their packages:

- `internal/engine/` — `discover_test.go`, `engine_test.go`, `gh_fetch_test.go`, `gh_poller_test.go`
- `internal/gitutil/` — `gitutil_test.go`
- `internal/mcp/` — `server_test.go`
- `internal/paths/` — `paths_test.go`
- `internal/provider/` — `provider_test.go`, `mcp_adapter_test.go`
- `internal/store/` — `store_test.go`
- `internal/term/` — `manager_test.go`

Run a single package's tests while iterating:

```bash
go test -v ./internal/provider/...
```

## Frontend Notes

All UI files live under `frontend/dist/`:

- `index.html` — Layout, modals, and tabbed Settings dialog
- `app.js` — Wails RPC bindings, board rendering, drag-and-drop/status transitions, terminal integration, and settings handlers
- `styles.css` — Dark theme styling (matching `#0d1117` window background)
- `vendor/` — Bundled `xterm.min.js`, `addon-fit.min.js`, `xterm.css`, and `SymbolsNerdFontMono-Regular.ttf`

Because `main.go` embeds `frontend/dist` with `//go:embed all:frontend/dist`, rebuild the Go binary after editing frontend files.

## Cross-Platform Considerations

- SQLite uses `modernc.org/sqlite` (pure Go, no CGO).
- PTY management is split into `internal/term/pty_unix.go` and `internal/term/pty_windows.go`.
- Autostart installation is split into `autostart_linux.go`, `autostart_darwin.go`, and `autostart_windows.go`.
- Always run `make vet` before committing to catch darwin/windows build issues in `internal/...`.
