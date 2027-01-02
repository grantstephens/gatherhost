package host

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/grantstephens/gather/instance"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/mailer"
)

//go:embed signup
var signupFiles embed.FS

var signupPages = template.Must(template.ParseFS(signupFiles, "signup/*.html"))

// Both file names have an underscore, which no site's directory can.
const (
	registryFile = "_sites.json"
	keyFile      = "_signup.key"
)

const (
	linkLife      = 24 * time.Hour
	sitesPerEmail = 3
	dailyMail     = 200
	maxStorage    = 500 << 20 // bytes, not counting backups
	smallUpdate   = 64 << 10
)

// label is what someone may put in front of the home domain.
var label = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)

var reserved = strings.Fields(`abuse account admin api app autodiscover bank billing blog cdn demo dev
	email ftp gather help hosting hostmaster imap login mail news official pay paypal pop postmaster
	root secure security shop signin smtp staging static status support test webmail webmaster
	whatsonlocal www`)

// signup lets members of the public create sites.
type signup struct {
	host   *Host
	opts   Options
	key    []byte
	mailer mailer.Mailer
	limit  limiter
	bots   http.Handler // the bot check's public paths, if there is one
	count  func(event string)

	mu    sync.Mutex // held while creating a site
	sites []Site     // those made by signup, as saved in registryFile
}

// openSignup opens the sites people have already made.
func (h *Host) openSignup(opts Options) error {
	s := &signup{host: h, opts: opts, count: counter(opts.Home), mailer: &mailer.SMTPClient{
		Host: opts.Mail.Host, Port: opts.Mail.Port, Username: opts.Mail.Username, Password: opts.Mail.Password,
	}}
	if opts.BotCheck != nil {
		var err error
		if s.bots, err = opts.BotCheck.proxy(s.clientIP); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return err
	}
	var err error
	if s.key, err = signingKey(filepath.Join(opts.DataDir, keyFile)); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(opts.DataDir, registryFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &s.sites); err != nil {
			return fmt.Errorf("parse %s: %w", registryFile, err)
		}
	}
	for _, site := range s.sites {
		site.Admin = "" // invited when it was made
		if err := h.open(site, opts, true); err != nil {
			return err
		}
	}
	h.signup = s
	return nil
}

func signingKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, 32)
	rand.Read(key) // never fails
	return key, os.WriteFile(path, key, 0o600)
}

// claim is what a confirmation link vouches for.
type claim struct {
	Name    string `json:"n"`
	Email   string `json:"e"`
	Expires int64  `json:"x"`
}

func (s *signup) sign(c claim) string {
	body, _ := json.Marshal(c) // strings and an int can't fail
	enc := base64.RawURLEncoding
	mac := hmac.New(sha256.New, s.key)
	mac.Write(body)
	return enc.EncodeToString(body) + "." + enc.EncodeToString(mac.Sum(nil))
}

func (s *signup) verify(token string) (claim, bool) {
	var c claim
	head, tail, _ := strings.Cut(token, ".")
	enc := base64.RawURLEncoding
	body, err1 := enc.DecodeString(head)
	sum, err2 := enc.DecodeString(tail)
	mac := hmac.New(sha256.New, s.key)
	mac.Write(body)
	if err1 != nil || err2 != nil || !hmac.Equal(sum, mac.Sum(nil)) || json.Unmarshal(body, &c) != nil {
		return c, false
	}
	return c, time.Now().Unix() < c.Expires
}

// available says why name can't be had by email, or returns nil. The caller
// holds s.mu.
func (s *signup) available(name, email string) error {
	if !label.MatchString(name) || strings.Contains(name, "--") {
		return errors.New("Use 3 to 40 lower-case letters, numbers or single hyphens.")
	}
	host := name + "." + s.opts.Home
	// A directory left by a removed site still holds its owner's data.
	_, err := os.Stat(filepath.Join(s.opts.DataDir, host))
	if _, open := s.host.Site(host); open || err == nil || slices.Contains(reserved, name) {
		return errors.New("That address is taken. Please try another.")
	}
	if len(s.sites) >= s.opts.MaxSignups {
		return errors.New("We're full for now. Email hello@hub13.xyz and we'll see what we can do.")
	}
	n := 0
	for _, site := range s.sites {
		if site.Admin == email {
			n++
		}
	}
	if n >= sitesPerEmail {
		return fmt.Errorf("That email address already has %d calendars.", n)
	}
	return nil
}

type page struct {
	Error, Name, Email, Token, Domain string
	BotCheck                          bool
	Trapped                           bool // the hidden field was filled
}

func (s *signup) render(w http.ResponseWriter, status int, name string, p page) {
	p.Domain, p.BotCheck = s.opts.Home, s.bots != nil
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "strict-origin") // confirmation links carry a token
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := signupPages.ExecuteTemplate(w, name, p); err != nil {
		log.Printf("signup page %s: %v", name, err)
	}
}

func (s *signup) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /start", func(w http.ResponseWriter, _ *http.Request) {
		s.render(w, http.StatusOK, "start.html", page{})
	})
	mux.HandleFunc("POST /start", s.request)
	if s.bots != nil {
		mux.Handle(botPrefix, s.bots)
	}
	mux.HandleFunc("GET /start/confirm", s.confirm)
	mux.HandleFunc("POST /start/confirm", s.create)
}

// request emails a confirmation link. Nothing is created or reserved yet.
func (s *signup) request(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	p := page{Name: strings.ToLower(strings.TrimSpace(r.PostFormValue("name"))), Email: strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))}
	if r.PostFormValue("website") != "" { // only a bot fills the hidden field
		p.Trapped = true
		s.render(w, http.StatusOK, "sent.html", p)
		return
	}
	fail := func(status int, message string) {
		p.Error = message
		s.render(w, status, "start.html", p)
	}
	if addr, err := mail.ParseAddress(p.Email); err != nil || addr.Address != p.Email {
		fail(http.StatusUnprocessableEntity, "That doesn't look like an email address.")
		return
	}
	s.mu.Lock()
	err := s.available(p.Name, p.Email)
	s.mu.Unlock()
	if err != nil {
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	// Checked last, as a pass is spent by being checked.
	if c := s.opts.BotCheck; c != nil {
		ok, err := c.verify(r.Context(), r.PostFormValue("cf-turnstile-response"))
		if err != nil {
			log.Printf("signup: bot check: %v", err)
			fail(http.StatusBadGateway, "We couldn't run our spam check. Please try again shortly.")
			return
		}
		if !ok {
			fail(http.StatusForbidden, "Our spam check didn't pass. Wait for it to finish and try again, or email hello@hub13.xyz and we'll set you up.")
			return
		}
	}
	if !s.limit.allow(s.clientIP(r), p.Email, time.Now()) {
		fail(http.StatusTooManyRequests, "Too many requests. Please try again later.")
		return
	}
	link := s.opts.PublicURL(s.opts.Home) + "/start/confirm?token=" +
		s.sign(claim{p.Name, p.Email, time.Now().Add(linkLife).Unix()})
	host := p.Name + "." + s.opts.Home
	if err := s.send(p.Email, "Confirm your calendar at "+host,
		"Someone, hopefully you, asked for a calendar at "+host+".\n\nOpen this link within 24 hours to set it up:\n"+link+
			"\n\nIf it wasn't you, ignore this email and nothing will be created."); err != nil {
		log.Printf("signup: confirmation email: %v", err)
		fail(http.StatusBadGateway, "We couldn't send the email. Please try again shortly.")
		return
	}
	s.render(w, http.StatusOK, "sent.html", p)
}

func (s *signup) clientIP(r *http.Request) string {
	if ip := r.Header.Get(s.opts.TrustedProxyHeader); ip != "" {
		return ip
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	return ip
}

func (s *signup) send(to, subject, text string) error {
	return s.mailer.Send(&mailer.Message{
		From:    mail.Address{Name: "What's On Local", Address: s.opts.Mail.From},
		To:      []mail.Address{{Address: to}},
		Subject: subject,
		Text:    text,
	})
}

// confirm shows the setup form. Mail scanners follow links, so only its
// submission creates anything.
func (s *signup) confirm(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	c, ok := s.verify(token)
	if !ok {
		s.render(w, http.StatusForbidden, "start.html", page{Error: "That link has expired or is incomplete. Please start again."})
		return
	}
	s.render(w, http.StatusOK, "setup.html", page{Name: c.Name, Email: c.Email, Token: token})
}

type setup struct {
	name, tagline, about, timezone, weekStart string
	anonymous, moderated, listed              bool
}

func (s *signup) create(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	token := r.PostFormValue("token")
	c, ok := s.verify(token)
	if !ok {
		s.render(w, http.StatusForbidden, "start.html", page{Error: "That link has expired. Please start again."})
		return
	}
	field := func(name string, max int) string {
		v := []rune(strings.TrimSpace(r.PostFormValue(name)))
		return string(v[:min(len(v), max)])
	}
	form := setup{
		name: field("title", 80), tagline: field("tagline", 120), about: field("about", 300),
		timezone: field("timezone", 64), weekStart: field("week_start", 8),
		anonymous: r.PostFormValue("anonymous") != "", moderated: r.PostFormValue("moderated") != "",
		listed: r.PostFormValue("listed") != "",
	}
	p := page{Name: c.Name, Email: c.Email, Token: token}
	fail := func(status int, message string) {
		p.Error = message
		s.render(w, status, "setup.html", p)
	}
	if form.name == "" || (form.weekStart != "monday" && form.weekStart != "sunday") {
		fail(http.StatusUnprocessableEntity, "Please give your calendar a name.")
		return
	}
	// "Local" would follow the server's clock.
	if _, err := time.LoadLocation(form.timezone); err != nil || form.timezone == "" || form.timezone == "Local" {
		fail(http.StatusUnprocessableEntity, "Choose a time zone such as Europe/London.")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(c.Name, c.Email); err != nil {
		fail(http.StatusConflict, err.Error())
		return
	}
	next, err := s.build(c, form)
	if err != nil {
		log.Printf("signup %s: %v", c.Name, err)
		fail(http.StatusInternalServerError, "Something went wrong on our side. Please try again.")
		return
	}
	s.count("calendar_created")
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// build creates the site and returns where its owner chooses a password. The
// caller holds s.mu and has checked the name is free.
func (s *signup) build(c claim, form setup) (next string, err error) {
	site := Site{Host: c.Name + "." + s.opts.Home, Timezone: form.timezone, Admin: c.Email, Unlisted: !form.listed}
	dir := filepath.Join(s.opts.DataDir, site.Host)
	added := false
	defer func() {
		if !added && err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	if err := s.writeSettings(dir, site, form); err != nil {
		return "", err
	}
	// Recorded before it is served, so a site never outlives its record.
	if err := s.save(append(s.sites, site)); err != nil {
		return "", err
	}
	// Opened afresh: Gather reads the page title only at startup.
	opening := site
	opening.Admin = ""
	if err := s.host.open(opening, s.opts, true); err != nil {
		return "", errors.Join(err, s.save(s.sites))
	}
	added = true
	s.sites = append(s.sites, site)

	i, _ := s.host.Site(site.Host)
	admin, err := createAdmin(i.App, c.Email)
	if err != nil || admin == nil {
		return "", errors.Join(errors.New("no admin created"), err)
	}
	token, err := admin.NewPasswordResetToken()
	if err != nil {
		return "", err
	}
	url := s.opts.PublicURL(site.Host)
	if err := s.send(c.Email, form.name+" is live", "Your calendar is at "+url+
		"\n\nNext steps:\n1. Choose a password, if you haven't: "+url+passwordPath+
		"\n2. Log in, then add a logo, colours and pages under Admin: "+url+"/admin"+
		"\n3. Add your first few events: "+url+"/submit"+
		"\n4. Share the address. People can subscribe by email, iCal or RSS.\n\nQuestions: hello@hub13.xyz"); err != nil {
		log.Printf("signup %s: welcome email: %v", c.Name, err)
	}
	if s.opts.Operator != "" {
		if err := s.send(s.opts.Operator, "New calendar: "+site.Host, form.name+"\n"+url+"\n"+c.Email); err != nil {
			log.Printf("signup %s: operator email: %v", c.Name, err)
		}
	}
	return url + passwordPath + "#" + token, nil
}

func (s *signup) writeSettings(dir string, site Site, form setup) (err error) {
	loc, err := time.LoadLocation(site.Timezone)
	if err != nil {
		return err
	}
	i, err := instance.Open(dir, instance.Config{BaseURL: s.opts.PublicURL(site.Host), Location: loc, Frontend: s.opts.Frontend})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, i.Close()) }()
	// Gather keeps one settings record, and makes it on first start.
	r, err := i.App.FindFirstRecordByFilter("settings", "")
	if err != nil {
		return err
	}
	r.Load(map[string]any{
		"instance_name": form.name, "instance_subtitle": form.tagline, "instance_description": form.about,
		"anonymous_submissions_enabled": form.anonymous, "moderation_enabled": form.moderated,
		"week_start": form.weekStart, "weekend_picks_enabled": true,
		// An owner chooses to federate; the address is then theirs for good.
		"ap_enabled": false,
	})
	return i.App.Save(r)
}

func (s *signup) save(sites []Site) error {
	raw, err := json.MarshalIndent(sites, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.opts.DataDir, registryFile)
	if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// restrict limits a self-made site. Its owner is a stranger, so it may not run
// scripts of their choosing under our domain. Its mail is capped because every
// site sends from one account, and its storage because they share one disk.
func restrict(app core.App, name string) {
	app.OnRecordValidate("settings").BindFunc(func(e *core.RecordEvent) error {
		for _, field := range []string{"custom_head", "umami_src", "umami_host_url"} {
			if e.Record.GetString(field) != "" {
				return fmt.Errorf("%s is not available on hosted calendars", field)
			}
		}
		return e.Next()
	})
	checkStorage := func(e *core.RecordRequestEvent) error {
		used, err := storageUsed(app.DataDir())
		if err != nil {
			return err
		}
		if used >= maxStorage {
			log.Printf("%s: storage limit reached", name)
			return e.Error(http.StatusInsufficientStorage, "This calendar has used all its storage. Email hello@hub13.xyz for help.", nil)
		}
		return e.Next()
	}
	app.OnRecordCreateRequest().BindFunc(checkStorage)
	app.OnRecordUpdateRequest().BindFunc(func(e *core.RecordRequestEvent) error {
		// A full site can still be moderated and edited.
		if n := e.Request.ContentLength; n >= 0 && n <= smallUpdate {
			return e.Next()
		}
		return checkStorage(e)
	})
	var mu sync.Mutex
	var day string
	var sent int
	app.OnMailerSend().BindFunc(func(e *core.MailerEvent) error {
		mu.Lock()
		if today := time.Now().UTC().Format(time.DateOnly); today != day {
			day, sent = today, 0
		}
		sent++
		over := sent > dailyMail
		mu.Unlock()
		if over {
			log.Printf("%s: daily email limit reached", name)
			return fmt.Errorf("daily limit of %d emails reached", dailyMail)
		}
		return e.Next()
	})
}

// storageUsed is the size of a site's database and uploads.
func storageUsed(dir string) (int64, error) {
	db, err := os.Stat(filepath.Join(dir, "data.db"))
	if err != nil {
		return 0, err
	}
	total := db.Size()
	err = filepath.WalkDir(filepath.Join(dir, core.LocalStorageDirName), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			var info fs.FileInfo
			if info, err = d.Info(); err == nil {
				total += info.Size()
			}
		}
		if errors.Is(err, fs.ErrNotExist) { // no uploads yet, or deleted meanwhile
			return nil
		}
		return err
	})
	return total, err
}

// limiter caps the confirmation emails strangers can make us send.
type limiter struct {
	mu          sync.Mutex
	hour        time.Time
	byIP, byTo  map[string]int
	day         string
	sentThisDay int
}

func (l *limiter) allow(ip, to string, now time.Time) bool {
	// One IPv6 connection has a whole network of addresses to pick from.
	if a, err := netip.ParseAddr(ip); err == nil && !a.Unmap().Is4() {
		ip = netip.PrefixFrom(a.WithZone(""), 48).Masked().String()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if hour := now.Truncate(time.Hour); !hour.Equal(l.hour) {
		l.hour, l.byIP, l.byTo = hour, map[string]int{}, map[string]int{}
	}
	if day := now.UTC().Format(time.DateOnly); day != l.day {
		l.day, l.sentThisDay = day, 0
	}
	if l.byIP[ip] >= 5 || l.byTo[to] >= 3 || l.sentThisDay >= 100 {
		return false
	}
	l.byIP[ip]++
	l.byTo[to]++
	l.sentThisDay++
	return true
}
