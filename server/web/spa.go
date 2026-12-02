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
		w.Header().Set("Cache-Control", cacheControl(r.URL.Path))
		if path.Ext(r.URL.Path) == ".webmanifest" {
			// The host's mime table may lack this type, and browsers reject a manifest served as octet-stream.
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		static.ServeHTTP(w, r)
	})
}

// cacheControl keeps the shell revalidating so a new deploy, and the service worker that tracks it,
// is seen on the next visit. Only fingerprinted build output may be cached for good.
func cacheControl(urlPath string) string {
	if strings.HasPrefix(urlPath, "/assets/") {
		return "public, max-age=31536000, immutable"
	}
	return "no-cache"
}
