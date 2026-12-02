package web

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:static
var files embed.FS

func Handler() (http.Handler, error) {
	assets, err := fs.Sub(files, "static/dist")
	if err != nil {
		return nil, fmt.Errorf("open SPA assets: %w", err)
	}
	return handler(assets), nil
}

func handler(assets fs.FS) http.Handler {
	static := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		name := strings.Trim(r.URL.Path, "/")
		if name != "" && fs.ValidPath(name) && path.Ext(name) == "" {
			if _, err := fs.Stat(assets, name); errors.Is(err, fs.ErrNotExist) {
				r = r.Clone(r.Context())
				r.URL.Path = "/"
			}
		}
		static.ServeHTTP(w, r)
	})
}
