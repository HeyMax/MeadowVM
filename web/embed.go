// Package web packages the standalone console into the meadowvm executable.
package web

import (
	"embed"
	"mime"
	"net/http"
	"path"
)

//go:embed *.html *.css *.js *.svg
var Assets embed.FS

// ServeAsset gives local and remote consoles the same embedded, reviewed UI.
// The proxy never fetches scripts from managed hosts.
func ServeAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Path
	if name == "/" {
		name = "/index.html"
	}
	switch name {
	case "/index.html", "/style.css", "/app.js", "/viewer.js", "/mark.svg", "/meadow.css", "/meadow.js", "/agents.js", "/agents.css", "/fleet.js", "/fleet.css":
		if b, err := Assets.ReadFile(name[1:]); err == nil {
			w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
			_, _ = w.Write(b)
			return
		}
	}
	http.NotFound(w, r)
}
