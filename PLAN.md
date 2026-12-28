# gatherhost: managed hosting for Gather

One deployment serving many Gather sites, on subdomains (free) or custom domains (paid). Self-hosting stays as it is today.

## 1. Architecture

### Options

| Option | Change to gather | Isolation | Cost per site | Verdict |
|---|---|---|---|---|
| A. `tenant_id` on every collection, one DB | Rewrite of rules, queries, hooks, settings | One missed filter leaks data | Lowest | No. Changes the core |
| B. One Go process, one PocketBase app and data dir per site, routed by `Host` | Extract startup into a package, remove process globals | Separate DBs, shared process | ~2 MB idle | **Recommended** |
| C. One gather process per site behind a supervisor | Almost none | Separate processes | Full process each (not measured) | Fallback |

### Measured (option B)

100 PocketBase apps with gather's migrations in one process, PocketBase 0.40.6. Empty data, one request each, no gather hooks or routes.

| Measure | Result |
|---|---|
| Memory per loaded site | ~1.7 MB (18 MB base, 186 MB at 100) |
| Goroutines per site | 10 |
| Load an existing site | 5 to 9 ms |
| Create a site by running migrations | ~300 ms |
| Empty data dir | 452 KB |

So phase 1 can keep every site loaded: no eviction, and cron jobs keep working unchanged. Figures with real data are in "Spike results" below.

### Shape

```
            *.tenants-domain / custom domains
                          |
                    TLS edge (Caddy)
                          |
        gatherhost (one Go binary)
        ├── host router: Host -> site handler
        ├── control plane: signup, sites, domains, billing, abuse
        │     (its own PocketBase app/DB, on a different domain)
        └── sites: gather instance x N, each with its own data dir
                          |
              Litestream (DBs) + object storage (uploads)
```

- One VM with a local SSD. SQLite needs local disk, and gather needs CGO (libwebp). This rules out Workers, and ephemeral-disk containers are a poor fit.
- Built to split from day one: each site is self-contained in its data dir, the control plane records which node holds it, and the router looks that up (serve locally or proxy). Moving a busy site is: stop it, copy or restore its data dir, change the node. Nothing shared between sites may live outside the control plane.
- Wildcard certificate (DNS-01) for subdomains. On-demand TLS for custom domains, with an "is this domain registered?" check against the control plane.
- A deploy restarts every site, so there is a short outage for all of them.

## 2. Changes to gather

None of these change behaviour for self-hosters. `main.go` stays a single-site server.

### Required

1. **Public instance package.** `main.go` is about 1,200 lines of setup and routes, and everything else is under `internal/`, which another module cannot import. Move it to something like `gather/instance`: `New(Config) (*Instance, error)` exposing an `http.Handler` and `Close()`.
2. **Config struct instead of env vars:** base URL, data dir, timezone, trusted proxy header, dev flag, hosted restrictions and limits. `main.go` fills it from env.
3. **Per-instance timezone.** Today `TZ` / `time.Local` is process-wide, used by recurrence, iCal, newsletter schedule, cron and ActivityPub. Pass a `*time.Location` through. `internal/seo/timefmt.go` hardcodes `Europe/London` (affects non-UK self-hosters today). This is the biggest and riskiest refactor.
4. **Replicate `apis.Serve`** for embedded use: migrations, router, CORS, `OnServe` trigger (which also starts cron), mux, shutdown.
5. **Mail injection.** Hosted mail uses a platform sender with per-site quotas, without the site owner touching SMTP settings.
6. **First-admin bootstrap.** Today: register, then promote in `/_/`. Hosted sites need the control plane to create the admin user and email a set-password link.
7. **Feature gates and limits:** storage, events, subscribers, emails per month, custom head code, custom CSS, federation.
8. **Startup writes.** Rate limits and the backup schedule are written on every boot. Hosted mode turns PocketBase backups off (every site would zip at 03:00) and may set different limits.

### Security fixes, worth doing for self-hosters too

- `deliverActivityWithKey` does no SSRF check. Inbox URLs come from remote actor documents, and `/api/ap/test-delivery` posts to any URL an admin supplies.
- The Umami endpoint is admin-supplied and requested server-side.
- The existing SSRF check resolves, then connects separately, so DNS rebinding can get past it. Use one HTTP client whose dialer rejects private addresses at connect time.

### Hosted restrictions

- **Block `/_/` and superuser login.** A superuser can change SMTP and S3 targets, edit schema, run backups and disable rate limits. Site owners get the app `admin` role only.
- Anything self-hosters do in `/_/` that hosted owners need must move into gather's admin UI: user roles, possibly OAuth.
- No custom head code on free sites (arbitrary JavaScript, so phishing risk).

### Repo boundary

gatherhost is its own repo and imports gather as a Go module. No fork. A binary that links gather is a combined work, and Nart Barileva and Bart Lauret own the copyright in their contributions, licensed only under AGPL (there is no CLA). So gatherhost is AGPL too, unless they agree to other terms or their code is replaced. Publishing gatherhost as AGPL needs nobody's permission.

## 3. Control plane

- **Signup:** email, verify, pick subdomain, name, timezone, create site. Create each site by running migrations (~300 ms). Never copy a template data dir: copies share auth signing secrets and ActivityPub keys, so a login on one site would work on another.
- **Data model:** `accounts`, `sites` (slug, state, plan, timezone), `domains` (hostname, verification, TLS state), `subscriptions`, `usage`, `audit_log`.
- **Site states:** provisioning, active, suspended (read-only or holding page), deleted (grace period, then purge).
- **Reserved names:** www, api, admin, mail, app, status and so on, plus a brand and abuse blocklist.
- **Dashboard:** manage sites, add a domain (show DNS records, check them), billing, export, delete.
- **Operator tools:** list sites, usage, suspend, impersonate with audit, abuse reports.

## 4. Domains

- Use a **separate registrable domain for sites**, not the marketing or dashboard domain. User content, abuse reports and blocklisting then stay away from your main domain. Submit it to the Public Suffix List early (slow, and acceptance is not guaranteed).
- **Custom domains:** verify ownership by DNS, then redirect the subdomain to the custom domain.
- **ActivityPub identity is tied to the domain.** Changing it strands followers. Options: (a) keep the federation identity on the first hostname forever; (b) enable federation only once the owner confirms the final domain; (c) implement `Move`, which covers Mastodon-style followers, with Mobilizon support unverified. Recommend (b): off by default, with a clear warning.
- **Edge choice:**
  - Caddy on-demand TLS: free, apex domains work with a plain A record.
  - Cloudflare for SaaS: 100 hostnames included, then $0.10 each, up to 50,000 ([plans](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/plans/)). Adds WAF and DDoS cover, but apex proxying is Enterprise-only.
  - Whichever is used, HTML must not be cached at the edge: gather serves bots and people different pages (see its `DEPLOY.md`).

## 5. Email

The main cost and abuse risk.

- Transactional provider (SES, Postmark, Resend or similar) with a platform sending domain, separate from your own mail domain.
- Free tier: moderator notifications, password resets, signup confirmations.
- Newsletter: capped or paid. Double opt-in already exists. Add per-site and global send limits, bounce and complaint handling, and auto-suspend.
- Paid custom domains: optionally verify their sending domain (SPF, DKIM, DMARC).

## 6. Data and operations

- **Backups:** Litestream to object storage. It has a `dir` / `pattern` / `watch` mode for many databases; test it at a realistic count. Uploads go to S3-compatible storage (PocketBase supports it, set per site by the platform) or are synced separately. Run restore drills, including restoring one site.
- **Upgrades:** gather releases are pinned in gatherhost's `go.mod`. On deploy: snapshot, migrate every site before serving it, keep a site that fails in maintenance without blocking the rest. Canary a few sites first. Migrations are forward-only in practice, so rollback means restore.
- **Resource limits:** lower PocketBase's default of 120 open DB connections per app, cap upload and image dimensions (decoding is shared memory), rate limit globally as well as per site.
- **Blast radius:** a panic in a background goroutine takes down every site. Add `recover` around gather's `go func()` calls.
- **Observability:** site ID on every log line (some gather code uses the global `log`), per-site usage metrics, uptime checks.
- **Portability:** export a site as a `pb_data` zip that self-hosted gather can run, and import the reverse. Settings encrypted with the platform key must be decrypted or cleared on export.

## 7. Legal

Terms, acceptable use policy, privacy policy, data processing agreement (site owners are controllers of their subscribers' data, you are the processor), takedown and abuse contact, UK/EU GDPR deletion and export, sales tax/VAT on subscriptions.

## 8. Phases

| Phase | Contents | Done when |
|---|---|---|
| 0. Spike | gatherhost serving 2 sites from a rough instance package; load test with seeded data | Two hosts, different timezones, no crossover; per-site memory under load known |
| 1. Gather refactor | Instance package, config, timezone, SSRF fixes, PR by PR | Gather's tests pass, self-host unchanged, released |
| 2. Private beta | Router, manual provisioning CLI, wildcard TLS, Litestream, `/_/` blocked, platform mail | A few real communities running; restore drill passed |
| 3. Public free tier | Signup, dashboard, limits, abuse tooling, legal pages | A stranger can create a working site unaided |
| 4. Paid | Billing, custom domains, higher limits, newsletter | Someone pays and their domain works |

Phase 0 goes first because it tests the assumption everything else rests on.

### Spike results (phase 0, done)

Code: gather branch `spike/instance` (worktree `gather/.worktrees/spike-instance`, uncommitted), and `host/`, `main.go`, `cmd/loadtest` here.

**Works.** Two sites in different timezones keep separate events, feeds, bot pages and actors; a login token from one is rejected by the other; `/_/` is not served. Self-hosted gather still passes its tests and lint and serves as before.

**Load.** 6-core desktop, each site with 300 events (30 weekly), 30 places, 10 tags. 30 s of mixed reads, 50 concurrent, spread across all sites.

| | 100 sites | 300 sites |
|---|---|---|
| Startup | 1.0 s | 2.8 s |
| Memory, idle | 154 MB | 406 MB |
| Memory, after load | 600 MB | 1,146 MB |
| Requests/s | 125 | 131 |
| p50 home page and event list | ~770 ms | ~750 ms |

After fixing the event list (below), 100 sites: 396 requests/s, p50 79 ms for the event list and 47 ms for the home page, same memory.

- Memory is fine: about 1.5 MB per idle site, 4 to 6 MB once it has had traffic.
- **CPU is the limit.** The event list and home page took ~80 ms each on an idle server, because gather looked up the place and tags of every occurrence in the next three months before cutting one page. **Fixed** ([gather#176](https://github.com/grantstephens/gather/pull/176)): it paginates first, and they now take ~10 ms. The same PR halves the sitemap's cost (18 ms to 9 ms); it was the slowest read in the load test (p50 330 ms).
- Not measured: writes, image uploads, email, federation delivery, migrating many sites on upgrade, lower database connection limits.

**Found on the way**
- Gather's module is named `gather`, so it can't be fetched. Rename to `github.com/grantstephens/gather`; gatherhost uses a local `replace` until then.
- `frontend/dist` is not in git, so the Go module has no frontend. gatherhost must build it (it passes it in as `instance.Config.Frontend`).
- The page title and description are read once at startup, so changing a site's name needs a restart. Must be fixed for hosting.
- Bot pages and emails now use the site's timezone rather than always `Europe/London`. This changes output for non-UK self-hosters, and fixes it.
- Offer prices are still hardcoded to GBP in the structured data.
- The superuser API is still reachable even without the dashboard. Block it in phase 2.

### Phase 1 status

Done: released in Gather v1.10.0.

| PR | Contents |
|---|---|
| [gather#178](https://github.com/grantstephens/gather/pull/178) | Per-site timezone |
| [gather#179](https://github.com/grantstephens/gather/pull/179) | Public `instance` package (stacked on #178) |
| [gather#180](https://github.com/grantstephens/gather/pull/180) | ActivityPub requests only reach public addresses |

The module rename is released too; gatherhost requires Gather v1.11.0.

### Phase 2 status

Decided: Portainer on the home Proxmox box, behind Nginx Proxy Manager and proxied Cloudflare DNS (a wildcard record, no tunnel), with Mailgun for mail.

Done and deployed at `demo.whatsonlocal.org`: platform SMTP settings on every site, first-admin invite with a password page (Gather has none, and PocketBase's lives under the blocked `/_/`), superuser login refused, Dockerfile and stack (`DEPLOY.md`). Sites are provisioned through the `SITES` variable.

Domain: whatsonlocal.org.

Left: back up the volume off the box. Before public signup: per-site sending limits, since every site shares one Mailgun reputation.

Left for phase 2: an option to restrict the Umami endpoint (self-hosters may use an internal one), and reading the page title and description per request instead of once at startup.

## 9. Decisions

### Made
- Site domain: TBD, something like `gather.xyz`.
- One shared process, designed so a busy site can be split off.
- gatherhost is a separate repo importing gather.
- A site can federate only once its owner has confirmed the final domain.

### Still open
Each has a suggested default.

### Product
1. Who is this for: UK community groups first, or anyone? (Affects timezone, legal, hosting region, language.) *Default: anyone, EU/UK hosted.*
2. Is this a business, or cover-the-costs for the community? *Default: cover costs.*
3. Free tier limits (storage, events, subscribers, emails)? *Default: unlimited events, 500 MB, no newsletter or a very small cap.*
4. What is paid: custom domain, newsletter, head code, federation, support? *Default: custom domain, newsletter volume, head code.*
5. Price and billing period? *Default: one plan, small monthly fee with an annual discount.*
6. Is "Powered by gather" removable? *Default: paid only.*
7. Do inactive free sites get removed? *Default: warn at 12 months, delete later.*

### Naming and domains
8. Exact site domain, and what for the dashboard and marketing?
10. Should free sites also have to be some days old before federating? One spammy site can get the whole domain blocked. *Default: yes.*

### Trust and safety
11. Open signup, waitlist, or manual approval? *Default: manual approval through beta.*
12. Can anyone have custom CSS or head code? *Default: CSS for all, head code paid.*
13. Who handles abuse reports, and how fast?
14. Do you need operator access into customer sites for support? *Default: yes, audited and stated in the terms.*

### Technical
17. gatherhost open source (AGPL)? *Default: yes.*
18. Host and budget (Hetzner, Fly, other)? *Default: one Hetzner VM plus S3-compatible storage.*
19. Caddy or Cloudflare at the edge? *Default: Caddy.*
20. Email provider?
21. Do hosted sites need social login? Per-site OAuth apps are painful. *Default: not at launch.*
22. Availability promise? A single VM means none worth writing down. *Default: best effort.*
23. Upgrade policy: everyone on the latest release, no pinning? *Default: yes.*

### Business admin
24. Which legal entity takes payments and holds the data?
25. Stripe, or a merchant of record that handles VAT (Paddle, Lemon Squeezy)? *Default: merchant of record.*
26. How much of your time per week can this take? It decides how much to automate before launch.

The one still blocking design work: 17.
