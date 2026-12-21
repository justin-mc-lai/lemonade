package main

import (
	"net/http"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func runWailsShell(handler http.Handler) error {
	wailsApp := application.New(application.Options{
		Name:        "Lemonade",
		Description: "Lemonade local workbench",
		Assets: application.AssetOptions{
			Handler:        handler,
			DisableLogging: true,
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})
	wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Lemonade",
		Width:            1280,
		Height:           820,
		MinWidth:         980,
		MinHeight:        640,
		URL:              "/",
		BackgroundColour: application.NewRGBA(247, 246, 243, 255),
	})
	return wailsApp.Run()
}
