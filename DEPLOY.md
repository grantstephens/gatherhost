# Deploying gatherhost

Cloudflare (proxied) → Nginx Proxy Manager → the Portainer stack in `docker-compose.yml`.

## Once

1. **Domain.** In Cloudflare keep a **proxied** wildcard record (`*.whatsonlocal.org`) pointing where your other sites do, and set SSL/TLS to Full (strict). The free edge certificate covers one level of subdomain. A DNS-only record pointing home would reveal the address.
2. **Nginx Proxy Manager.** Add one proxy host for `*.whatsonlocal.org` forwarding to port 8094 of the Docker host (8090 is perthshire.events), with a wildcard certificate from the Cloudflare DNS challenge.
3. **Mailgun.** Add and verify a sending domain (for example `mg.whatsonlocal.org`) and create SMTP credentials for it. Use `smtp.mailgun.org` if the domain is in the US region.
4. **Stack.** Create it from this repository with these variables. Set `PORT=8094`. CI publishes the image on every push to `main` and watchtower picks it up within the hour. The live values of the secrets are in `homelab/.env` (`WHATSONLOCAL_*`).

| Variable | Value |
|---|---|
| `SITES` | `[{"host":"perth.whatsonlocal.org","timezone":"Europe/London","admin":"you@whatsonlocal.org"}]` |
| `PB_ENCRYPTION_KEY` | `openssl rand -hex 16`. Keep a copy: without it the data can't be read |
| `SMTP_HOST` | default `smtp.eu.mailgun.org` |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | the Mailgun SMTP credentials |
| `MAIL_FROM` | for example `events@mg.whatsonlocal.org` |

## Adding a site

Add it to the stack's `SITES` variable and redeploy. A new site's `admin` is emailed a link to choose a password. If it expires, `https://<site>/set-password` sends another.

Removing a site from `SITES` stops serving it; its data stays in the volume.

`HOME_HOST` (default `whatsonlocal.org`) serves the home page in `host/homepage` on the bare domain, redirects `www` to it, and gives each site a "Hosting" page in its footer. The home page lists every site except demos and ones with `"unlisted": true`. Demo sites are sent with `X-Robots-Tag: noindex`.

## Self-serve signup

With `HOME_HOST`, mail and `MAX_SIGNUPS` above zero, anyone can create `<name>.HOME_HOST` at `/start`, after confirming their email address. `OPERATOR_EMAIL` is told about each one. Signups are recorded in `_sites.json` in the data volume.

The form is screened by a [Detomate](https://github.com/grantstephens/detomate) sidecar in the stack, so set `DETOMATE_SECRET` (32 or more random characters). Its rules are inline in `docker-compose.yml`. If it is down, signup is refused.

Sites made this way can't add custom head code or their own analytics scripts, send at most 200 emails a day, and stop accepting new records and uploads once their database and images reach 500 MB. Backups come on top of that.

To remove one, delete its entry from `_sites.json` and restart. Its data stays in the volume and its name can't be claimed again until that directory is deleted. The bare domain needs its own DNS records, certificate name and proxy host name.

`"demo": true` fills a site with made-up repeating events, and each night restores any that were deleted.

## Notes

- `CF-Connecting-IP` is trusted for rate limiting, so only Cloudflare should be able to reach the reverse proxy, over both IPv4 and IPv6.
- Superuser login and the `/_/` dashboard are disabled.
- Each site keeps seven daily backups inside the volume. That is no protection against losing the disk: back up the volume elsewhere too.
