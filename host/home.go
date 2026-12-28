package host

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/pocketbase/pocketbase/core"
)

//go:embed homepage
var homeFiles embed.FS

// homeHandler serves the pages about the service itself, on the bare domain.
func homeHandler() http.Handler {
	files, err := fs.Sub(homeFiles, "homepage")
	if err != nil {
		panic(err) // the directory is embedded above
	}
	server := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if _, err := fs.Stat(files, name); err != nil || name == "404.html" {
			page, _ := fs.ReadFile(files, "404.html")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write(page)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=600")
		server.ServeHTTP(w, r)
	})
}

// linkHome gives a site a footer page that leads to the service's home page.
// Owners can edit it or take it out of the footer.
func linkHome(app core.App, homeURL string) error {
	_, err := findOrCreate(app, "pages", "slug", "hosting", map[string]any{
		"title": "Hosting",
		"content": `<p>This site is run by its organisers and hosted by <a href="` + homeURL + `">whatsonlocal.org</a>, ` +
			`using the open source <a href="https://github.com/grantstephens/gather">Gather</a> events calendar.</p>` +
			`<p><a href="` + homeURL + `/#how">How it works, and how to get a calendar for your own town or group</a>.</p>`,
		"show_in_footer": true,
		"sort_order":     100,
	})
	return err
}
