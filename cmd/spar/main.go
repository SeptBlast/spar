// Command spar is the Spar desktop app (Wails v2).
package main

import (
	"log/slog"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"

	"github.com/SeptBlast/spar/internal/buildinfo"
	wailsapp "github.com/SeptBlast/spar/internal/transport/wails"
	"github.com/SeptBlast/spar/web"
)

func main() {
	app := wailsapp.New(wailsapp.CoreBootstrap)
	// The asset server is served in-process by the webview's custom scheme
	// handler; no TCP listener is opened in a production build.
	err := wails.Run(&options.App{
		Title:     "Spar",
		Width:     1440,
		Height:    900,
		MinWidth:  960,
		MinHeight: 600,
		AssetServer: &assetserver.Options{
			Assets: web.Dist(),
		},
		OnStartup:  app.Startup,
		OnShutdown: app.Shutdown,
		Bind:       []any{app},
		// A file dropped on the window must not navigate the webview away.
		DragAndDrop: &options.DragAndDrop{DisableWebViewDrop: true},
		Mac: &mac.Options{
			// Standard 28px title band (no toolbar): the traffic lights sit centred in
			// it, and the web header matches that height in px (AppShell).
			TitleBar: mac.TitleBarHidden(),
			About: &mac.AboutInfo{
				Title:   "Spar",
				Message: "Kubernetes IDE\nVersion " + buildinfo.Version + "\nApache License 2.0",
			},
		},
	})
	if err != nil {
		slog.Error("spar: run", "err", err)
		os.Exit(1)
	}
}
