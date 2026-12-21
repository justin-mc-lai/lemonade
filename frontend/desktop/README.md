# Lemonade desktop workbench

`cmd/lemonade-desktop` is a Wails 3.1 desktop application. By default it opens a
native window backed by the system WebView (WKWebView on macOS, WebView2 on
Windows, WebKitGTK on Linux) and serves the workbench through the same embedded
`http.Handler` used by the API.

## Run

```sh
# Default: native Wails 3 window with system WebView
go run ./cmd/lemonade-desktop

# Production build; works offline when the Go module cache is populated
GOPROXY=off go build -tags production -o /tmp/lemonade-desktop ./cmd/lemonade-desktop

# Bounded local HTTP fallback for headless development and automated tests
go run ./cmd/lemonade-desktop -web
LEMONADE_DESKTOP_ADDR=127.0.0.1:47832 go run ./cmd/lemonade-desktop
LEMONADE_DESKTOP_WEB=1 go run ./cmd/lemonade-desktop
```

`wails3` v3.1.0 is optional for local development; `go build -tags production`
links the Wails v3 runtime directly and does not require the CLI. The Wails
module and its dependencies are pinned in `go.mod` / `go.sum`.

## UI assets

`backend/assets/` holds the served UI used by the Go binary. `src/` is the Vite
source of truth; copy `index.html`, `app.css`, and `app.js` to `backend/assets/`
when changing the UI.

`npm install --offline` cannot resolve the cached React/Vite metadata in this
environment. The Go binary therefore serves these plain HTML/CSS/JS assets
directly inside the Wails WebView. No Node runtime is required at runtime, while
the JSON API, view models, status dictionary, accessibility text, collapsed
diagnostics, and observable behavior stay identical to the Vite target.
