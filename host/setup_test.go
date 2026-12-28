package host

import (
	"bufio"
	"io"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// fakeSMTP accepts mail and hands each message to the test.
func fakeSMTP(t *testing.T) (Mail, <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	messages := make(chan string, 10)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				in := bufio.NewReader(conn)
				say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
				say("220 ready")
				for {
					line, err := in.ReadString('\n')
					if err != nil {
						return
					}
					switch verb := strings.ToUpper(line); {
					case strings.HasPrefix(verb, "DATA"):
						say("354 go")
						var msg strings.Builder
						for {
							l, err := in.ReadString('\n')
							if err != nil || l == ".\r\n" {
								break
							}
							msg.WriteString(l)
						}
						messages <- msg.String()
						say("250 ok")
					case strings.HasPrefix(verb, "QUIT"):
						say("221 bye")
						return
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	host, port, _ := net.SplitHostPort(l.Addr().String())
	n, _ := strconv.Atoi(port)
	return Mail{Host: host, Port: n, From: "events@mg.example.test"}, messages
}

func postJSON(h *Host, host, path, body string) (int, string) {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Host = host
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

var link = regexp.MustCompile(`https://london\.example\.test/set-password#([\w.-]+)`)

func TestInvitedAdminCanSetPasswordAndLogIn(t *testing.T) {
	mail, messages := fakeSMTP(t)
	data := t.TempDir()
	open := func() *Host {
		t.Helper()
		h, err := Open([]Site{{Host: london, Timezone: "Europe/London", Admin: "owner@example.test"}}, Options{
			DataDir:   data,
			PublicURL: func(host string) string { return "https://" + host },
			Frontend:  fstest.MapFS{"index.html": {Data: []byte("<title>Gather</title>")}},
			Mail:      &mail,
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open()

	body, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(<-messages)))
	if err != nil {
		t.Fatal(err)
	}
	m := link.FindSubmatch(body)
	if m == nil {
		t.Fatalf("no password link in invite:\n%s", body)
	}
	if !strings.Contains(get(t, h, london, "/set-password"), "confirm-password-reset") {
		t.Error("password page not served")
	}

	code, res := postJSON(h, london, "/api/collections/users/confirm-password-reset",
		`{"token":"`+string(m[1])+`","password":"correct horse","passwordConfirm":"correct horse"}`)
	if code != http.StatusNoContent {
		t.Fatalf("set password: %d %s", code, res)
	}
	code, res = postJSON(h, london, "/api/collections/users/auth-with-password",
		`{"identity":"owner@example.test","password":"correct horse"}`)
	if code != http.StatusOK || !strings.Contains(res, `"role":"admin"`) {
		t.Fatalf("log in: %d %s", code, res)
	}

	// A restart must not invite them again.
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h = open()
	defer func() { _ = h.Close() }()
	if len(messages) != 0 {
		t.Errorf("sent another invite: %s", <-messages)
	}
}

func TestSuperusersCannotLogIn(t *testing.T) {
	h := openTwo(t)
	site, _ := h.Site(london)
	save(t, site.App, "_superusers", map[string]any{"email": "root@example.test"})

	// by name and by collection id
	col, err := site.App.FindCollectionByNameOrId("_superusers")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"_superusers", "_SuperUsers", col.Id} {
		code, body := postJSON(h, london, "/api/collections/"+name+"/auth-with-password",
			`{"identity":"root@example.test","password":"a-long-test-password"}`)
		if code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestHealthNeedsNoSite(t *testing.T) {
	h := openTwo(t)
	if code, _ := request(h, http.MethodGet, "localhost:8090", "/healthz"); code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
}
