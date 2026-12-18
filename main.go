package main

import (
	"context"
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/benyallan/luz-writer/internal/app"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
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

	core, err := app.New(app.Options{
		Emit: runtime.EventsEmit,
		Quit: runtime.Quit,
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
