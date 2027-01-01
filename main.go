package main

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"syscall"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/benyallan/luz-writer/internal/app"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/plugins/sandbox"
)

// assets embeds the Vite build output. frontend/dist/.gitkeep is committed so the
// pattern matches on a clean checkout before the frontend is built (LW-107).
//
//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// When this process was started as the TeX sandbox trampoline
	// (ADR-0002 R-4), this applies the limits and execs the engine; it never
	// returns then. It must run before wails.Run.
	engines.RunTrampolineIfRequested()
	// The same for the process that runs the script of a plugin.
	sandbox.RunWorkerIfRequested()

	frontend, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		log.Fatalf("luz-writer: %v", err)
	}
	dataDir := ""
	if d, err := os.UserConfigDir(); err != nil {
		log.Printf("luz-writer: no plugins: %v", err)
	} else {
		dataDir = filepath.Join(d, "luz-writer")
	}
	core, err := app.New(app.Options{
		// TrustedPublishers is not set yet: no plugin can be installed until it is decided who is trusted.
		DataDir: dataDir,
		OpenPluginDialog: func(ctx context.Context, title string) (string, error) {
			return runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{
				Title: title, Filters: []runtime.FileFilter{{DisplayName: "Luz Writer plugins (*.luzplugin)", Pattern: "*.luzplugin"}},
			})
		},
		Assets: frontend,
		Emit:   runtime.EventsEmit,
		Quit:   runtime.Quit,
		Exit:   func() { os.Exit(0) },
		Show:   showWindow,
		OnEvent: func(ctx context.Context, name string, cb func(data ...any)) func() {
			return runtime.EventsOn(ctx, name, cb)
		},
		OpenDirectoryDialog: func(ctx context.Context, title string) (string, error) {
			return runtime.OpenDirectoryDialog(ctx, runtime.OpenDialogOptions{Title: title, CanCreateDirectories: true})
		},
	})
	if err != nil {
		log.Fatalf("luz-writer: %v", err)
	}

	// Wails quits on the first of these signals only, and then waits for the author when some text
	// cannot be saved; Terminate does not (LW-280).
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		for range signals {
			core.Terminate()
		}
	}()

	err = wails.Run(&options.App{
		Title:  "Luz Writer",
		Width:  1024,
		Height: 768,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 27, G: 38, B: 54, A: 1},
		OnStartup:        core.OnStartup,
		OnBeforeClose:    core.OnBeforeClose,
		OnShutdown:       core.OnShutdown,
		ErrorFormatter:   app.FormatError,
		Bind:             core.Bind(),
	})
	if err != nil {
		log.Fatalf("luz-writer: %v", err)
	}
}

// showWindow brings the main window back when it is minimised or hidden.
func showWindow(ctx context.Context) {
	if goruntime.GOOS == "windows" {
		// There, unminimising a maximised window would shrink it.
		if runtime.WindowIsMinimised(ctx) {
			runtime.WindowUnminimise(ctx)
		}
		return
	}
	runtime.Show(ctx)
	runtime.WindowUnminimise(ctx)
}
