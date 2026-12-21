package main

import (
	"os"
	"strings"
	"testing"
)

func TestWails3SystemWebViewWiring(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	mainSrc := read("main.go")
	for _, want := range []string{
		`webMode := flag.Bool("web"`,
		`LEMONADE_DESKTOP_WEB`,
		`LEMONADE_DESKTOP_ADDR`,
		`runWailsShell(app.Handler())`,
		`backend.RunLocal(ctx, addr, app.Handler())`,
	} {
		if !strings.Contains(mainSrc, want) {
			t.Errorf("main.go missing Wails/web selection wiring %q", want)
		}
	}

	wailsSrc := read("wails.go")
	for _, want := range []string{
		`"github.com/wailsapp/wails/v3/pkg/application"`,
		`application.New(application.Options{`,
		`Assets: application.AssetOptions{`,
		`Handler:`,
		`wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{`,
	} {
		if !strings.Contains(wailsSrc, want) {
			t.Errorf("wails.go missing Wails 3 WebView wiring %q", want)
		}
	}

	mod := read("../../go.mod")
	if !strings.Contains(mod, "github.com/wailsapp/wails/v3 v3.1.0") {
		t.Error("go.mod must pin github.com/wailsapp/wails/v3 v3.1.0")
	}
}
