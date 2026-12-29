package host

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// BotCheck is a Detomate service serving its Turnstile-compatible API.
type BotCheck struct {
	// URL is where gatherhost reaches it. Browsers never do.
	URL    string
	Secret string
}

const botPrefix = "/__detomate/"

// botPaths are those a browser needs. The rest, notably verification and
// administration, are for servers only.
var botPaths = regexp.MustCompile(`^/__detomate/((a|h|hi|ping|r)/.*|continue|api/(start|answer|heavy|pass)|api/up/.*|turnstile/v0/(api\.js|frame))$`)

var botClient = &http.Client{Timeout: 5 * time.Second}

func (b *BotCheck) proxy(clientIP func(*http.Request) string) (http.Handler, error) {
	target, err := url.Parse(b.URL)
	if err != nil || target.Host == "" {
		return nil, fmt.Errorf("bot check URL %q is not one", b.URL)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
		// The service believes these from us, so a client's own must not pass.
		for name := range r.Out.Header {
			if strings.HasPrefix(name, "X-Detomate-") || strings.HasPrefix(name, "X-Edge-") {
				delete(r.Out.Header, name)
			}
		}
		r.Out.Header.Set("X-Forwarded-For", clientIP(r.In))
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !botPaths.MatchString(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	}), nil
}

// verify reports whether token is an unspent pass.
func (b *BotCheck) verify(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	form := url.Values{"secret": {b.Secret}, "response": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(b.URL, "/")+botPrefix+"turnstile/v0/siteverify", strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := botClient.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	var out struct {
		Success bool     `json:"success"`
		Errors  []string `json:"error-codes"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return false, fmt.Errorf("status %d: %w", res.StatusCode, err)
	}
	// Our own misconfiguration is not the visitor failing the check.
	for _, code := range out.Errors {
		if strings.HasSuffix(code, "input-secret") {
			return false, fmt.Errorf("refused our secret: %s", code)
		}
	}
	return out.Success, nil
}
