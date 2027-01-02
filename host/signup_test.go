package host

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pocketbase/pocketbase/tools/mailer"
)

type outbox []*mailer.Message

func (o *outbox) Send(m *mailer.Message) error { *o = append(*o, m); return nil }

func post(h *Host, host, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	r.Host = host
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSignup(t *testing.T) {
	dir := t.TempDir()
	// A directory left behind by a removed site must not be claimable.
	if err := os.Mkdir(filepath.Join(dir, "gone.example.test"), 0o700); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		DataDir:    dir,
		PublicURL:  func(host string) string { return "https://" + host },
		Frontend:   fstest.MapFS{"index.html": {Data: []byte("<title>Gather</title>")}},
		Mail:       &Mail{Host: "127.0.0.1", Port: 1, From: "noreply@example.test"},
		Home:       "example.test",
		MaxSignups: 2,
	}
	h, err := Open(nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	var sent outbox
	h.signup.mailer = &sent
	var counted []string
	h.signup.count = func(event string) { counted = append(counted, event) }
	const home = "example.test"

	for _, name := range []string{"ab", "Bad_Name", "xn--x", "../etc", "www", "admin", "gone"} {
		w := post(h, home, "/start", url.Values{"name": {name}, "email": {"a@b.test"}})
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d", name, w.Code)
		}
	}
	if w := post(h, home, "/start", url.Values{"name": {"camden"}, "email": {"not an address"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad email: %d", w.Code)
	}
	if w := post(h, home, "/start", url.Values{"name": {"camden"}, "email": {"a@b.test"}, "website": {"spam"}}); w.Code != http.StatusOK || len(sent) != 0 || strings.Contains(w.Body.String(), "signup_started") {
		t.Errorf("honeypot: %d, %d sent", w.Code, len(sent))
	}

	if w := post(h, home, "/start", url.Values{"name": {"Camden"}, "email": {"Owner@B.test"}}); w.Code != http.StatusOK || len(sent) != 1 {
		t.Fatalf("request: %d, %d sent: %s", w.Code, len(sent), w.Body)
	} else if !strings.Contains(w.Body.String(), "signup_started") {
		t.Error("a started signup is not counted")
	}
	token := regexp.MustCompile(`token=(\S+)`).FindStringSubmatch(sent[0].Text)[1]
	if _, ok := h.Site("camden.example.test"); ok {
		t.Fatal("created before the email was confirmed")
	}
	// The link's token must not reach the analytics, by address or referrer.
	page := httptest.NewRecorder()
	confirm := httptest.NewRequest(http.MethodGet, "/start/confirm?token="+token, nil)
	confirm.Host = home
	h.ServeHTTP(page, confirm)
	if !strings.Contains(page.Body.String(), `data-exclude-search="true"`) || page.Header().Get("Referrer-Policy") != "strict-origin" {
		t.Error("the confirmation page could leak its token")
	}
	if _, ok := h.Site("camden.example.test"); ok {
		t.Fatal("following the link must not create anything")
	}
	forged := h.signup.sign(claim{"evil", "a@b.test", time.Now().Add(-time.Minute).Unix()})
	for _, bad := range []string{token + "x", forged, ""} {
		if code, _ := request(h, http.MethodGet, home, "/start/confirm?token="+bad); code != http.StatusForbidden {
			t.Errorf("token %q: %d", bad, code)
		}
	}

	form := url.Values{"token": {token}, "title": {"Camden <Listings>"}, "timezone": {"Local"}, "week_start": {"monday"}, "moderated": {"on"}, "listed": {"on"}}
	if w := post(h, home, "/start/confirm", form); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("Local time zone: %d", w.Code)
	}
	form.Set("timezone", "Europe/London")
	w := post(h, home, "/start/confirm", form)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "https://camden.example.test/set-password#") {
		t.Fatalf("create: %d %q %s", w.Code, loc, w.Body)
	}
	if w := post(h, home, "/start/confirm", form); w.Code != http.StatusConflict {
		t.Errorf("replayed link: %d", w.Code)
	}
	if !slices.Equal(counted, []string{"calendar_created"}) {
		t.Errorf("counted %q, want the one calendar made", counted)
	}

	site, ok := h.Site("camden.example.test")
	if !ok {
		t.Fatal("no site")
	}
	if body := get(t, h, "camden.example.test", "/submit"); !strings.Contains(body, "<title>Camden &lt;Listings&gt;</title>") {
		t.Errorf("title: %s", body)
	}
	admin, err := site.App.FindAuthRecordByEmail("users", "owner@b.test")
	if err != nil || admin.GetString("role") != "admin" {
		t.Fatalf("admin: %v", err)
	}
	password := strings.Split(loc, "#")[1]
	if got, err := site.App.FindAuthRecordByToken(password, "passwordReset"); err != nil || got.Id != admin.Id {
		t.Errorf("password token: %v", err)
	}
	settings, err := site.App.FindFirstRecordByFilter("settings", "id != ''")
	if err != nil || settings.GetBool("anonymous_submissions_enabled") || !settings.GetBool("moderation_enabled") || settings.GetBool("ap_enabled") {
		t.Fatalf("settings not applied: %v", err)
	}
	if !strings.Contains(get(t, h, home, "/"), "Camden &lt;Listings&gt;</a>") {
		t.Error("not listed on the home page")
	}

	settings.Set("custom_head", "<script></script>")
	if err := site.App.Save(settings); err == nil {
		t.Error("a self-made site added a script")
	}
	for range dailyMail {
		_ = site.App.NewMailClient().Send(&mailer.Message{})
	}
	if err := site.App.NewMailClient().Send(&mailer.Message{}); err == nil || !strings.Contains(err.Error(), "daily limit") {
		t.Errorf("mail cap: %v", err)
	}

	member := `{"email":"m%d@b.test","password":"password12345","passwordConfirm":"password12345"}`
	if code, body := postJSON(h, "camden.example.test", "/api/collections/users/records", fmt.Sprintf(member, 1)); code != http.StatusOK {
		t.Fatalf("create before the storage limit: %d %s", code, body)
	}
	uploads := filepath.Join(dir, "camden.example.test", "storage", "x")
	if err := os.MkdirAll(uploads, 0o700); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(uploads, "big")
	if err := errors.Join(os.WriteFile(big, nil, 0o600), os.Truncate(big, maxStorage)); err != nil {
		t.Fatal(err)
	}
	if code, body := postJSON(h, "camden.example.test", "/api/collections/users/records", fmt.Sprintf(member, 2)); code != http.StatusInsufficientStorage {
		t.Errorf("create over the storage limit: %d %s", code, body)
	}
	auth, err := admin.NewStaticAuthToken(0)
	if err != nil {
		t.Fatal(err)
	}
	for size, want := range map[int]int{10: http.StatusOK, smallUpdate: http.StatusInsufficientStorage} {
		r := httptest.NewRequest(http.MethodPatch, "/api/collections/settings/records/"+settings.Id,
			strings.NewReader(`{"instance_description":"`+strings.Repeat("a", size)+`"}`))
		r.Host = "camden.example.test"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%d byte update over the storage limit: %d %s, want %d", size, w.Code, w.Body, want)
		}
	}
	if err := os.Remove(big); err != nil {
		t.Fatal(err)
	}

	// Sites survive a restart, and still count against the cap.
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	opts.MaxSignups = 1
	h, err = Open(nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	get(t, h, "camden.example.test", "/submit")
	if w := post(h, home, "/start", url.Values{"name": {"other"}, "email": {"c@b.test"}}); !strings.Contains(w.Body.String(), "full for now") {
		t.Errorf("site cap: %d %s", w.Code, w.Body)
	}
}

func TestSignupLimiter(t *testing.T) {
	var l limiter
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for range 3 {
		if !l.allow("ip", "a", now) {
			t.Fatal("limited too soon")
		}
	}
	if l.allow("ip", "a", now) {
		t.Error("one address got a fourth email")
	}
	l.allow("ip", "b", now)
	l.allow("ip", "c", now)
	if l.allow("ip", "d", now) {
		t.Error("one client made a sixth request")
	}
	if !l.allow("ip", "a", now.Add(time.Hour)) {
		t.Error("limit never lifts")
	}

	l = limiter{}
	for i := range 6 {
		n := strconv.Itoa(i)
		if got := l.allow("2001:db8:1:"+n+"::1", n, now); got != (i < 5) {
			t.Errorf("request %d from one IPv6 network: allowed = %v", i+1, got)
		}
		if !l.allow("192.0.2."+n, "v4-"+n, now) || !l.allow("::ffff:198.51.100."+n, "mapped-"+n, now) {
			t.Error("separate IPv4 clients share a limit")
		}
	}
	if !l.allow("2001:db8:2::1", "other", now) {
		t.Error("another IPv6 network is limited too")
	}
}
