# Lemonade desktop workbench

`backend/assets/` holds the served UI used by the Go binary. `src/` is the Vite
source of truth; copy `index.html`, `app.css`, and `app.js` to `backend/assets/`
when changing the UI.

`npm install --offline` cannot resolve the cached React/Vite metadata in this
environment. The Go binary therefore serves these plain HTML/CSS/JS assets
directly. This is the bounded fallback from the kickoff: no system WebView and
no Node runtime are required, while the JSON API, view models, status
dictionary, accessibility text, collapsed diagnostics, and observable behavior
are identical to the Vite target.
