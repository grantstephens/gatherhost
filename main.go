// Command gatherhost serves many Gather sites from one process.
//
// There is no control plane yet: sites come from the SITES environment variable
// or a JSON file, mail from SMTP_* and MAIL_FROM, and the home page's domain from
// HOME_HOST. MAX_SIGNUPS turns on self-serve signup under that domain, screened by the
// Detomate service at DETOMATE_URL.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"gatherhost/host"
)

func main() {
	var (
		addr     = flag.String("addr", "127.0.0.1:8090", "listen address")
		sitesArg = flag.String("sites", "sites.json", "JSON list of {host, timezone, admin, demo, unlisted}; SITES overrides it")
		dataDir  = flag.String("data", "data", "directory holding one data dir per site")
		frontend = flag.String("frontend", "build/frontend/dist", "built Gather frontend")
		scheme   = flag.String("scheme", "http", "public URL scheme")
		port     = flag.String("public-port", "8090", "public URL port, empty for the scheme's default")
		proxy    = flag.String("trusted-proxy-header", "", "client IP header set by the reverse proxy")
	)
	flag.Parse()

	mail, err := mailFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv("PB_ENCRYPTION_KEY") == "" {
		log.Println("[WARN] PB_ENCRYPTION_KEY is not set: each site stores the SMTP password unencrypted")
	}

	var botCheck *host.BotCheck
	if u := os.Getenv("DETOMATE_URL"); u != "" {
		botCheck = &host.BotCheck{URL: u, Secret: os.Getenv("DETOMATE_SECRET")}
	}

	var maxSignups int
	if v := os.Getenv("MAX_SIGNUPS"); v != "" {
		if maxSignups, err = strconv.Atoi(v); err != nil {
			log.Fatalf("MAX_SIGNUPS: %v", err)
		}
	}

	if err := run(*addr, *sitesArg, host.Options{
		Mail:       mail,
		Home:       os.Getenv("HOME_HOST"),
		MaxSignups: maxSignups,
		Operator:   os.Getenv("OPERATOR_EMAIL"),
		BotCheck:   botCheck,
		DataDir:    *dataDir,
		PublicURL: func(h string) string {
			if *port != "" {
				h += ":" + *port
			}
			return *scheme + "://" + h
		},
		Frontend:           os.DirFS(*frontend),
		TrustedProxyHeader: *proxy,
	}); err != nil {
		log.Fatal(err)
	}
}

// mailFromEnv returns nil when no SMTP account is configured.
func mailFromEnv() (*host.Mail, error) {
	m := host.Mail{
		Host:     os.Getenv("SMTP_HOST"),
		Port:     587,
		Username: os.Getenv("SMTP_USERNAME"),
		Password: os.Getenv("SMTP_PASSWORD"),
		From:     os.Getenv("MAIL_FROM"),
	}
	if m.Username == "" && m.Password == "" && m.From == "" {
		return nil, nil
	}
	if m.Host == "" || m.From == "" {
		return nil, errors.New("mail needs both SMTP_HOST and MAIL_FROM")
	}
	if port := os.Getenv("SMTP_PORT"); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil {
			return nil, fmt.Errorf("SMTP_PORT: %w", err)
		}
		m.Port = n
	}
	return &m, nil
}

func loadSites(file string) ([]host.Site, error) {
	raw := []byte(os.Getenv("SITES"))
	if len(raw) == 0 {
		var err error
		if raw, err = os.ReadFile(file); err != nil {
			return nil, err
		}
	}
	var sites []host.Site
	if err := json.Unmarshal(raw, &sites); err != nil {
		return nil, fmt.Errorf("parse sites: %w", err)
	}
	return sites, nil
}

func run(addr, sitesFile string, opts host.Options) error {
	sites, err := loadSites(sitesFile)
	if err != nil {
		return err
	}

	start := time.Now()
	h, err := host.Open(sites, opts)
	if err != nil {
		return err
	}
	log.Printf("opened %d sites in %s", len(sites), time.Since(start).Round(time.Millisecond))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	stopped := make(chan error, 1)
	go func() {
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stopped <- server.Shutdown(timeout)
	}()

	log.Printf("listening on %s", addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return errors.Join(err, h.Close())
	}
	return errors.Join(<-stopped, h.Close())
}
