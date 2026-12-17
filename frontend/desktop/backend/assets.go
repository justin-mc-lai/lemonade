package desktop

import (
	"embed"
	"net/http"
)

//go:embed assets/*
var embeddedAssets embed.FS

// AssetHandler serves the local UI without a system WebView or Node runtime.
// This is the bounded fallback when Wails/npm dependencies are unavailable
// offline: the same view model and HTTP contract still drive the UI.
func AssetHandler() *AssetServer {
	return &AssetServer{}
}

type AssetServer struct{}

func (s *AssetServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Path
	if name == "/" || name == "" {
		name = "/index.html"
	}
	data, err := embeddedAssets.ReadFile("assets" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case hasSuffix(name, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case hasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case hasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func hasSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}
