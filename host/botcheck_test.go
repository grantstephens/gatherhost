package host

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSignupBotCheck(t *testing.T) {
	bots := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/siteverify") {
			if r.PostFormValue("secret") != "s" {
				io.WriteString(w, `{"success":false,"error-codes":["invalid-input-secret"]}`)
			} else if r.PostFormValue("response") == "good" {
				io.WriteString(w, `{"success":true}`)
			} else {
				io.WriteString(w, `{"success":false,"error-codes":["invalid-input-response"]}`)
			}
			return
		}
		io.WriteString(w, r.URL.Path+" for "+r.Header.Get("X-Forwarded-For")+r.Header.Get("X-Edge-Tcp-Rtt"))
	}))
	t.Cleanup(bots.Close)
	opts := Options{
		DataDir:            t.TempDir(),
		PublicURL:          func(host string) string { return "https://" + host },
		Frontend:           fstest.MapFS{"index.html": {Data: []byte("<title>Gather</title>")}},
		TrustedProxyHeader: "CF-Connecting-IP",
		Mail:               &Mail{Host: "127.0.0.1", Port: 1, From: "noreply@example.test"},
		Home:               "example.test",
		MaxSignups:         5,
		BotCheck:           &BotCheck{URL: bots.URL, Secret: "s"},
	}
	h, err := Open(nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	var sent outbox
	h.signup.mailer = &sent
	const home = "example.test"

	if body := get(t, h, home, "/start"); !strings.Contains(body, "cf-turnstile") {
		t.Error("no widget on the form")
	}
	got := get(t, h, home, "/__detomate/turnstile/v0/api.js", "CF-Connecting-IP", "203.0.113.7", "X-Edge-Tcp-Rtt", "1")
	if got != "/__detomate/turnstile/v0/api.js for 203.0.113.7" {
		t.Errorf("proxied: %q", got)
	}
	for _, path := range []string{"/__detomate/turnstile/v0/siteverify", "/__detomate/api/verify", "/__detomate/admin/mix", "/__detomate/check"} {
		if code, _ := request(h, http.MethodGet, home, path); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, code)
		}
	}

	try := func(token string) int {
		return post(h, home, "/start", url.Values{"name": {"camden"}, "email": {"a@b.test"}, "cf-turnstile-response": {token}}).Code
	}
	for _, token := range []string{"", "bad"} {
		if code := try(token); code != http.StatusForbidden || len(sent) != 0 {
			t.Errorf("token %q: %d, %d sent", token, code, len(sent))
		}
	}
	if code := try("good"); code != http.StatusOK || len(sent) != 1 {
		t.Errorf("good token: %d, %d sent", code, len(sent))
	}

	// Neither a wrong secret nor a dead service lets anyone through.
	h.signup.opts.BotCheck = &BotCheck{URL: bots.URL, Secret: "wrong"}
	if code := try("good"); code != http.StatusBadGateway {
		t.Errorf("wrong secret: %d", code)
	}
	h.signup.opts.BotCheck = &BotCheck{URL: bots.URL, Secret: "s"}
	bots.Close()
	if code := try("good"); code != http.StatusBadGateway || len(sent) != 1 {
		t.Errorf("service down: %d, %d sent", code, len(sent))
	}
}
