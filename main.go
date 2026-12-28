package main

import (
	"embed"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"

	"kabanx/internal/autostart"
	"kabanx/internal/mcp"
	"kabanx/internal/paths"
	"kabanx/internal/store"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIcon []byte

func main() {
	// Subcommand dispatch BEFORE initializing the Wails window.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "mcp":
			runMCP(os.Args[2:])
			return
		case "install-autostart":
			runInstallAutostart()
			return
		case "list":
			runCLIList(os.Args[2:])
			return
		case "add":
			runCLIAdd(os.Args[2:])
			return
		case "status":
			runCLIStatus(os.Args[2:])
			return
		}
	}

	fs := flag.NewFlagSet("kabanx", flag.ExitOnError)
	dbFlag := fs.String("db", "", "Path to SQLite database (default: OS config dir/kabanx/kabanx.db, or KABANX_DB env (falls back to legacy CKB_DB / ckb/ckb.db))")
	maxWorkers := fs.Int("max-workers", 3, "Maximum concurrent worker agents across different repos")
	_ = fs.Parse(os.Args[1:])

	dbPath := paths.DBPath(*dbFlag)
	lockPath := paths.LockPath(dbPath)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		log.Fatalf("create data directory: %v", err)
	}

	// Cross-platform single-instance lock via gofrs/flock
	fileLock := flock.New(lockPath)
	locked, err := fileLock.TryLock()
	if err != nil {
		log.Fatalf("acquire dispatch lock %s: %v", lockPath, err)
	}
	if !locked {
		log.Fatalf("another kabanx instance is already running (lock: %s)", lockPath)
	}
	defer func() {
		_ = fileLock.Unlock()
	}()

	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("open database %s: %v", dbPath, err)
	}
	defer st.Close()

	app := NewApp(st, dbPath, lockPath, *maxWorkers)

	err = wails.Run(&options.App{
		Title:            "kabanx — AI Work Manager",
		Width:            1440,
		Height:           900,
		MinWidth:         960,
		MinHeight:        640,
		BackgroundColour: &options.RGBA{R: 13, G: 17, B: 23, A: 255},
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind: []interface{}{
			app,
		},
		Linux: &linux.Options{
			Icon:                appIcon,
			WindowIsTranslucent: false,
		},
		Mac: &mac.Options{
			TitleBar: mac.TitleBarDefault(),
			About: &mac.AboutInfo{
				Title:   "kabanx",
				Message: "Multi-repo AI work manager and Kanban board for AI coding agents",
			},
		},
	})
	if err != nil {
		log.Fatalf("wails error: %v", err)
	}
}

func runMCP(args []string) {
	// Never write logs to stdout in `kabanx mcp`.
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	fs.SetOutput(os.Stderr)
	dbFlag := fs.String("db", "", "Path to SQLite database")
	_ = fs.Parse(args)

	dbPath := paths.DBPath(*dbFlag)
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kabanx mcp: open db %s: %v\n", dbPath, err)
		os.Exit(1)
	}
	defer st.Close()

	srv := mcp.NewServer(st, os.Stderr)
	if err := srv.Serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "kabanx mcp: %v\n", err)
		os.Exit(1)
	}
}

func runInstallAutostart() {
	written, err := autostart.Install()
	if err != nil {
		fmt.Fprintf(os.Stderr, "install-autostart failed: %v\n", err)
		os.Exit(1)
	}
	for _, p := range written {
		fmt.Println("Installed:", p)
	}
}
