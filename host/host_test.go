package host

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pocketbase/pocketbase/core"
)

const (
	london   = "london.example.test"
	auckland = "auckland.example.test"
)

func openTwo(t *testing.T) *Host {
	t.Helper()
	h, err := Open([]Site{
		{Host: london, Timezone: "Europe/London"},
		{Host: auckland, Timezone: "Pacific/Auckland"},
	}, Options{
		DataDir:   t.TempDir(),
		PublicURL: func(host string) string { return "https://" + host },
		Frontend:  fstest.MapFS{"index.html": {Data: []byte("<title>Gather</title>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	return h
}

func request(h *Host, method, host, path string, header ...string) (int, string) {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Body)
	return w.Code, string(body)
}

func get(t *testing.T, h *Host, host, path string, header ...string) string {
	t.Helper()
	code, body := request(h, http.MethodGet, host, path, header...)
	if code != http.StatusOK {
		t.Fatalf("GET %s%s: %d %s", host, path, code, body)
	}
	return body
}

func save(t *testing.T, app core.App, collection string, fields map[string]any) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatal(err)
	}
	r := core.NewRecord(col)
	r.Load(fields)
	if col.IsAuth() {
		r.SetPassword("a-long-test-password")
	}
	if err := app.Save(r); err != nil {
		t.Fatalf("save %s: %v", collection, err)
	}
	return r
}

func TestSitesDoNotShareData(t *testing.T) {
	h := openTwo(t)

	// Tuesday 19:00 in London is Wednesday 08:00 in Auckland.
	ids := map[string]string{}
	for host, title := range map[string]string{london: "Ceilidh", auckland: "Hangi"} {
		site, _ := h.Site(host)
		ids[host] = save(t, site.App, "events", map[string]any{
			"title":           title,
			"description":     title,
			"start_datetime":  "2027-01-05 19:00:00.000Z",
			"status":          "published",
			"recurrence_rule": "FREQ=WEEKLY;COUNT=3",
		}).Id
	}

	for _, c := range []struct{ host, mine, theirs, tzid, when string }{
		{london, "Ceilidh", "Hangi", "TZID=Europe/London:20270105T190000", "Tuesday 5 January 2027, 7:00 PM"},
		{auckland, "Hangi", "Ceilidh", "TZID=Pacific/Auckland:20270106T080000", "Wednesday 6 January 2027, 8:00 AM"},
	} {
		list := get(t, h, c.host, "/api/events/expanded?start=2027-01-01&end=2027-01-31")
		if !strings.Contains(list, c.mine) || strings.Contains(list, c.theirs) {
			t.Errorf("%s: wrong events: %s", c.host, list)
		}
		feed := get(t, h, c.host, "/feed.ics")
		if !strings.Contains(feed, c.tzid) || strings.Contains(feed, c.theirs) {
			t.Errorf("%s: wrong feed: %s", c.host, feed)
		}
		page := get(t, h, c.host, "/event/"+ids[c.host], "User-Agent", "Googlebot")
		if !strings.Contains(page, c.when) || !strings.Contains(page, "https://"+c.host) {
			t.Errorf("%s: want %q in bot page: %s", c.host, c.when, page)
		}
		actor := get(t, h, c.host, "/ap/actor")
		if !strings.Contains(actor, "https://"+c.host+"/ap/actor") {
			t.Errorf("%s: wrong actor: %s", c.host, actor)
		}
	}
}

func TestAuthTokenIsOnlyGoodOnItsOwnSite(t *testing.T) {
	h := openTwo(t)

	var token string
	for _, host := range []string{london, auckland} {
		site, _ := h.Site(host)
		// Same id and email on both, so only the signing secret differs.
		u := save(t, site.App, "users", map[string]any{
			"id": "sameuserid00001", "email": "admin@example.test", "role": "admin",
		})
		if host == london {
			var err error
			if token, err = u.NewAuthToken(); err != nil {
				t.Fatal(err)
			}
		}
	}

	for host, want := range map[string]int{london: http.StatusOK, auckland: http.StatusUnauthorized} {
		if code, body := request(h, http.MethodGet, host, "/api/newsletter/admin", "Authorization", token); code != want {
			t.Errorf("%s: got %d, want %d: %s", host, code, want, body)
		}
	}
}

func TestRoutingByHost(t *testing.T) {
	h := openTwo(t)

	for _, host := range []string{london, "LONDON.example.test.", london + ":8443"} {
		if code, _ := request(h, http.MethodGet, host, "/api/health"); code != http.StatusOK {
			t.Errorf("%s: %d", host, code)
		}
	}
	for _, host := range []string{"nobody.example.test", "example.test", ""} {
		if code, _ := request(h, http.MethodGet, host, "/api/health"); code != http.StatusNotFound {
			t.Errorf("%q: %d, want 404", host, code)
		}
	}
	if code, body := request(h, http.MethodGet, london, "/_/"); strings.Contains(body, "PocketBase") {
		t.Errorf("dashboard is served: %d %s", code, body)
	}
}

func TestOpenRejectsBadSites(t *testing.T) {
	for _, s := range []Site{
		{Host: "../escape", Timezone: "UTC"},
		{Host: "a.test", Timezone: ""},
		{Host: "a.test", Timezone: "Mars/Olympus"},
	} {
		if h, err := Open([]Site{s}, Options{DataDir: t.TempDir()}); err == nil {
			_ = h.Close()
			t.Errorf("%+v: opened", s)
		}
	}
}
