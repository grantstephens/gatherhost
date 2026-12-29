package host

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pocketbase/pocketbase/core"
)

func TestHomePageAndSiteLink(t *testing.T) {
	opts := Options{
		DataDir:   t.TempDir(),
		PublicURL: func(host string) string { return "https://" + host },
		Frontend:  fstest.MapFS{"index.html": {Data: []byte("<title>Gather</title>")}},
		Home:      "example.test",
	}
	h, err := Open([]Site{
		{Host: london, Timezone: "Europe/London"},
		{Host: auckland, Timezone: "Pacific/Auckland", Unlisted: true},
		{Host: "demo.localhost", Timezone: "Europe/London", Demo: true},
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if body := get(t, h, "Example.test:443", "/"); !strings.Contains(body, "How it works") {
		t.Errorf("home page: %s", body)
	}
	body := get(t, h, "example.test", "/")
	if !strings.Contains(body, `href="https://`+london+`/"`) || strings.Contains(body, auckland) || strings.Contains(body, "demo.localhost/") {
		t.Errorf("only the listed calendar belongs on the home page: %s", body)
	}
	if !strings.Contains(body, "<!--email_off--><a") {
		t.Error("Cloudflare is free to hide the contact address")
	}
	site, _ := h.Site(london)
	col, err := site.App.FindCollectionByNameOrId("settings")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := site.App.FindFirstRecordByFilter(col, "id != ''")
	if err != nil {
		settings = core.NewRecord(col)
	}
	settings.Set("instance_name", "<Camden> listings")
	if err := site.App.Save(settings); err != nil {
		t.Fatal(err)
	}
	if body := get(t, h, "example.test", "/"); !strings.Contains(body, "&lt;Camden&gt; listings</a>") {
		t.Errorf("renamed calendar: %s", body)
	}
	for name, want := range map[string]string{"demo.localhost": "noindex", london: ""} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = name
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("X-Robots-Tag"); got != want {
			t.Errorf("%s: X-Robots-Tag %q, want %q", name, got, want)
		}
	}
	for _, path := range []string{"/robots.txt", "/sitemap.xml", "/llms.txt", "/style.css", "/favicon.svg"} {
		get(t, h, "example.test", path)
	}
	for _, path := range []string{"/nope", "/404.html", "/../home.go", "/api/collections/users/records"} {
		if code, _ := request(h, http.MethodGet, "example.test", path); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, code)
		}
	}

	r := httptest.NewRequest(http.MethodGet, "/sitemap.xml?a=1", nil)
	r.Host = "www.example.test"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if loc := w.Header().Get("Location"); w.Code != http.StatusMovedPermanently || loc != "https://example.test/sitemap.xml?a=1" {
		t.Errorf("www: %d %q", w.Code, loc)
	}

	page := get(t, h, london, "/api/collections/pages/records")
	if !strings.Contains(page, `"slug":"hosting"`) || !strings.Contains(page, `https://example.test/#how`) {
		t.Errorf("site has no hosting page: %s", page)
	}

	if _, err := Open([]Site{{Host: "example.test", Timezone: "Europe/London"}}, opts); err == nil {
		t.Error("a site took the home page's address")
	}
}
