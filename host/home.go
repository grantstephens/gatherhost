package host

import (
	"bytes"
	"cmp"
	"embed"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/pocketbase/pocketbase/core"
)

//go:embed homepage
var homeFiles embed.FS

// calendar is a site the home page links to.
type calendar struct {
	host, URL string
	app       core.App
}

type listedCalendar struct{ Name, Host, URL string }

// names reads what each calendar calls itself now, so a rename shows up without
// a restart.
func names(calendars []calendar) []listedCalendar {
	out := make([]listedCalendar, len(calendars))
	for i, c := range calendars {
		name := c.host
		if s, err := c.app.FindFirstRecordByFilter("settings", "id != ''"); err == nil {
			name = cmp.Or(s.GetString("instance_name"), name)
		}
		out[i] = listedCalendar{name, c.host, c.URL}
	}
	slices.SortFunc(out, func(a, b listedCalendar) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// homeHandler serves the pages about the service itself, on the bare domain.
func (h *Host) homeHandler() http.Handler {
	files, err := fs.Sub(homeFiles, "homepage")
	if err != nil {
		panic(err) // the directory is embedded above
	}
	// html/template drops comments, and these two stop Cloudflare hiding the
	// address from readers without JavaScript.
	index := template.Must(template.New("index.html").Funcs(template.FuncMap{
		"emailOff": func() template.HTML { return "<!--email_off-->" },
		"emailOn":  func() template.HTML { return "<!--/email_off-->" },
	}).ParseFS(files, "index.html"))
	server := http.FileServerFS(files)
	static := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		switch name {
		case "":
			var page bytes.Buffer
			h.mu.RLock()
			calendars := slices.Clone(h.listed)
			h.mu.RUnlock()
			data := struct {
				Signup    bool
				Calendars []listedCalendar
			}{h.signup != nil, names(calendars)}
			if err := index.Execute(&page, data); err != nil {
				log.Printf("home page: %v", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=600")
			_, _ = w.Write(page.Bytes())
			return
		case "index.html":
			http.Redirect(w, r, "/", http.StatusMovedPermanently)
			return
		}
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
	if h.signup == nil {
		return static
	}
	mux := http.NewServeMux()
	mux.Handle("/", static)
	h.signup.routes(mux)
	return mux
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
