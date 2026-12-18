package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed assets
var assetsFS embed.FS

// staticHandler serves the embedded single-page panel. The page itself is
// readable without a token; it reads the one-time token from the URL and
// presents it as a header on every API call.
func staticHandler() http.Handler {
	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		// The directory is embedded at build time; this cannot fail.
		panic(err)
	}
	return http.FileServerFS(sub)
}
