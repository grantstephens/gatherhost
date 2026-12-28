package host

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHomePageAndSiteLink(t *testing.T) {
	opts := Options{
		DataDir:   t.TempDir(),
		PublicURL: func(host string) string { return "https://" + host },
		Frontend:  fstest.MapFS{"index.html": {Data: []byte("<title>Gather</title>")}},
		Home:      "example.test",
	}
	h, err := Open([]Site{{Host: london, Timezone: "Europe/London"}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if body := get(t, h, "Example.test:443", "/"); !strings.Contains(body, "How it works") {
		t.Errorf("home page: %s", body)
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
