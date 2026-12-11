package main

import (
	"embed"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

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

	// Create an instance of the app structure
	app := NewApp()

	// Create application with options
	err := wails.Run(&options.App{
		Title:  "Luz Writer",
		Width:  1024,
		Height: 768,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 27, G: 38, B: 54, A: 1},
		OnStartup:        app.startup,
		Bind: []interface{}{
			app,
		},
	})

	if err != nil {
		println("Error:", err.Error())
	}
}
