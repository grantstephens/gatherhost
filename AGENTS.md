# gatherhost

Managed hosting for Gather, at whatsonlocal.org: many sites from one Go process, routed by `Host`, on subdomains (free) or custom domains (paid). `PLAN.md` is the source of truth for design, phases and open questions.

## Where code lives

- Here: host router (`host/`), server entry point (`main.go`), load test (`cmd/loadtest`), home page and self-serve signup (`host/homepage`, `host/signup.go`), bot check (`host/botcheck.go`, a Detomate sidecar). Later: dashboard, custom domains, billing.
- Gather itself: `../gather`. Site behaviour belongs there, in the public `instance/` package (`Register`, `Open`, `Config`).
- `go.mod` requires a released Gather. To try unreleased changes, add a temporary `replace` pointing at a `../gather` checkout.

## Status

Phase 0 (spike) is done; results are in PLAN.md "Spike results". Operator sites come from `SITES`; signups are recorded in `_sites.json` in the data dir.

Phase 1, the Gather refactor (instance package, per-site timezone, SSRF fixes), is released in Gather v1.10.0. Phase 2 (private beta) is in progress: Mailgun mail, admin invites and the Portainer stack are done and deployed (`DEPLOY.md`).

## Decisions made

- Separate repo importing Gather as a Go module, no fork. AGPL-3.0: a binary linking Gather is a combined work and Gather has contributors with no CLA.
- One shared process, one PocketBase app and data dir per site, built so a busy site can be moved to another node. Nothing shared between sites may live outside the control plane.
- Self-hosted Gather must behave as before; its `main.go` stays a single-site server.
- A site can federate only once its owner has confirmed the final domain.
- Create sites by running migrations, never by copying a template data dir (copies share auth secrets and ActivityPub keys).
- Block `/_/` and superuser login; site owners get the app `admin` role only.
- Site domain is whatsonlocal.org. Runs as a Portainer stack at home behind Cloudflare; mail goes through Mailgun SMTP. Billing etc. are still open (PLAN.md §9).

## Commands

No Makefile or linter config here; CI runs `go vet` and `go test`. Gather needs CGO and libwebp.

```bash
go build ./...
go test ./...
# before running: build the frontend (not in git; tests don't need it)
mkdir -p build && cp -r "$(go list -m -f '{{.Dir}}' github.com/grantstephens/gather)/frontend" build/ && chmod -R u+w build
(cd build/frontend && npm ci && npm run build)
go run . -sites sites.json      # 127.0.0.1:8090; sites in ./data
# load test
go run ./cmd/loadtest -seed -data data -sites sites.json   # 100 sites, 300 events each; overwrites sites.json
go run ./cmd/loadtest -sites sites.json -pid <PID>         # against a running gatherhost
```

`sites.json` is `[{"host": "a.localhost", "timezone": "Europe/London"}]`. Other flags are in `main.go`.

For Gather changes, its own `AGENTS.md` applies (`make lint`; CI runs `go test -race ./...`).

## Deploy, data, logs

Deployed: stack `whatsonlocal` in Portainer behind NPM, demo site `demo.whatsonlocal.org`. CI publishes `ghcr.io/grantstephens/gatherhost` on every push to `main`; it runs as a Portainer stack (`DEPLOY.md`). Each site's data is `data/<host>/` (`-data` flag); `data/`, `sites.json` and the binary are gitignored. The server logs to the console. `LOG_STDOUT=1` also prints each site's PocketBase logs (dev mode). `PB_ENCRYPTION_KEY` is read from env and shared by all sites; without it sensitive settings are stored unencrypted.

## Gotchas

- Code a host can run must not read env vars or `time.Local`: add an `instance.Config` field and use `tz.Of(app)`.
- Every site needs an explicit timezone; hosts must be lower-case DNS names because they name the data dir.
- Every site takes a daily 03:00 backup into the same volume; nothing copies it off the box yet.
- Page title and description are read once at startup, so renaming a site needs a restart. Must be fixed for hosting.
- `loadtest -seed` copies a template, so seeded sites share secrets. Measurement only.
- A deploy restarts every site, and a panic in a background goroutine takes all of them down.
