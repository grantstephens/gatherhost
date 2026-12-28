// Package host serves many Gather sites from one process, picking the site by
// the request's Host header. Each site has its own data directory.
package host

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/grantstephens/gather/instance"
)

// Site describes one hosted site.
type Site struct {
	Host     string `json:"host"`
	Timezone string `json:"timezone"`
	// Admin is emailed an invite if the site has no admin yet.
	Admin string `json:"admin,omitempty"`
	// Demo fills the site with made-up repeating events.
	Demo bool `json:"demo,omitempty"`
}

// Options apply to every site.
type Options struct {
	DataDir string
	// PublicURL turns a site's host into its base URL.
	PublicURL          func(host string) string
	Frontend           fs.FS
	TrustedProxyHeader string
	// Mail sends every site's email. Without it sites can't send any.
	Mail *Mail
	// Home is the bare domain that describes the service. Sites link to it, and
	// www. on it redirects there. Empty serves no home page.
	Home string
}

// Host routes requests to sites. The set of sites is fixed once opened.
type Host struct {
	sites map[string]*instance.Instance
	home  string
	pages http.Handler
}

// hostname matches a lower-case DNS name. A site's host names its data
// directory, so nothing else is accepted.
var hostname = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// Open loads every site, creating those that don't exist yet.
func Open(sites []Site, opts Options) (*Host, error) {
	h := &Host{sites: make(map[string]*instance.Instance, len(sites))}
	if opts.Home != "" {
		h.home, h.pages = opts.Home, homeHandler()
	}
	for _, s := range sites {
		if err := h.open(s, opts); err != nil {
			return nil, errors.Join(err, h.Close())
		}
	}
	return h, nil
}

func (h *Host) open(s Site, opts Options) error {
	if !hostname.MatchString(s.Host) {
		return fmt.Errorf("invalid host %q", s.Host)
	}
	if _, dup := h.sites[s.Host]; dup {
		return fmt.Errorf("duplicate host %q", s.Host)
	}
	if opts.Home != "" && (s.Host == opts.Home || s.Host == "www."+opts.Home) {
		return fmt.Errorf("site %s: that is the home page's address", s.Host)
	}
	// LoadLocation("") is UTC, which would silently put events on wrong days.
	if s.Timezone == "" {
		return fmt.Errorf("site %s: no timezone", s.Host)
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return fmt.Errorf("site %s: %w", s.Host, err)
	}
	if s.Admin != "" && opts.Mail == nil {
		return fmt.Errorf("site %s: inviting an admin needs mail to be configured", s.Host)
	}
	baseURL := opts.PublicURL(s.Host)
	i, err := instance.Open(filepath.Join(opts.DataDir, s.Host), instance.Config{
		BaseURL:            baseURL,
		Location:           loc,
		Frontend:           opts.Frontend,
		TrustedProxyHeader: opts.TrustedProxyHeader,
	})
	if err != nil {
		return err
	}
	h.sites[s.Host] = i
	disableSuperusers(i.App)
	if opts.Mail != nil {
		if err := configureMail(i.App, s.Host, baseURL, *opts.Mail); err != nil {
			return fmt.Errorf("site %s: %w", s.Host, err)
		}
	}
	if opts.Home != "" {
		if err := linkHome(i.App, opts.PublicURL(opts.Home)); err != nil {
			return fmt.Errorf("site %s: %w", s.Host, err)
		}
	}
	if s.Demo {
		if err := keepDemo(i.App, s.Host, loc); err != nil {
			return fmt.Errorf("site %s: %w", s.Host, err)
		}
	}
	if s.Admin != "" {
		if err := inviteAdmin(i.App, s.Admin); err != nil {
			return fmt.Errorf("site %s: %w", s.Host, err)
		}
	}
	return nil
}

// Site returns the site serving host, which may carry a port.
func (h *Host) Site(host string) (*instance.Instance, bool) {
	i, ok := h.sites[hostName(host)]
	return i, ok
}

func hostName(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	site, ok := h.Site(r.Host)
	name := hostName(r.Host)
	switch {
	case h.home != "" && name == h.home:
		h.pages.ServeHTTP(w, r)
	case h.home != "" && name == "www."+h.home:
		http.Redirect(w, r, "https://"+h.home+r.URL.RequestURI(), http.StatusMovedPermanently)
	case ok && r.URL.Path == passwordPath:
		servePasswordPage(w)
	case ok:
		site.Handler.ServeHTTP(w, r)
	case r.URL.Path == "/healthz":
		// for the container's health check, which knows no site's name
		_, _ = w.Write([]byte("ok"))
	default:
		http.Error(w, "no such site", http.StatusNotFound)
	}
}

// Close closes every site.
func (h *Host) Close() error {
	var errs []error
	for _, i := range h.sites {
		errs = append(errs, i.Close())
	}
	return errors.Join(errs...)
}
