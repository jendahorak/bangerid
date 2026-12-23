# Deployment: Design

Status: design. Not implemented.

## Goal

- Bangerid runs on a public VPS with its own domain and HTTPS.
- Only people that the owner chooses can open it.
- Bots, scanners and scrapers never reach the Go server, so they cannot load the VPS or the Spotify API quota.
- The setup is simple: one VPS, one domain, one free security service, no Docker, no Kubernetes.

## Summary of the Choice

| Part | Choice | Cost |
|---|---|---|
| VPS | Hetzner Cloud CX22 (2 vCPU, 4 GB RAM, Ubuntu 24.04 LTS) | about 4 EUR per month |
| Domain | Any registrar; Cloudflare Registrar is simplest (at cost, DNS is already in Cloudflare) | about 10 EUR per year for `.com` |
| DNS, HTTPS, bot filter | Cloudflare (free plan) | 0 |
| Access control | Cloudflare Zero Trust Access (free up to 50 users) | 0 |
| Connection to the VPS | Cloudflare Tunnel (`cloudflared`) | 0 |
| Admin access (SSH) | Tailscale (free personal plan) | 0 |
| Process manager | systemd | 0 |

Total: about 5 EUR per month.

## Main Idea: The VPS Has No Open Ports

```
user browser
   │ https://bangerid.example.com
   ▼
Cloudflare edge ── HTTPS certificate, DDoS and bot filter, rate limits
   │
   ├─ Cloudflare Access: "Is this email on the allow list?"
   │     no  ──► login page of Cloudflare (one-time code by email). The request stops here.
   │     yes ──► signed cookie + header Cf-Access-Jwt-Assertion
   ▼
Cloudflare Tunnel (outbound connection, started by cloudflared on the VPS)
   ▼
VPS: cloudflared ──► 127.0.0.1:3000 Go server (bangerid)

owner laptop ── Tailscale (private network) ──► VPS SSH
```

- `cloudflared` on the VPS opens an outbound connection to Cloudflare. Cloudflare sends the requests back through it.
- So the VPS firewall blocks all inbound traffic. Port 80, port 443 and port 22 are closed to the internet.
- A scanner that finds the VPS IP address finds nothing to connect to. This is the main protection against "Chinese bots": they cannot reach the server at all.
- Cloudflare Access checks the identity before a request goes into the tunnel. A user that is not on the list never sends one request to the Go server.

Analogy: the VPS is a house with no doors. The only way in is a private tube to a guarded reception (Cloudflare). The guard has the guest list.

## Why Not the Usual Setup

| Option | Problem |
|---|---|
| Open port 443 + Caddy/nginx + Basic Auth | Bots hit the server directly. Basic Auth is weak against password guessing and needs fail2ban. You maintain the TLS and the proxy. |
| App-level login in Go (own user table) | More code, more security risk, and you must write the protection yourself. |
| Only Spotify login | Spotify login is not an allow list. Anyone with a Spotify account can reach the server, and each visit can start Spotify API calls. |
| Tailscale for all users | Good security, but each friend must install Tailscale. Hard for non-technical users. |

Cloudflare Access + Tunnel gives the strong option with no code.

## Two Allow Lists

There are two allow lists. Both must contain each user:

1. **Cloudflare Access policy:** the email addresses that can open the site.
2. **Spotify Developer Dashboard, "Users and Access":** in Development Mode, a Spotify app works only for the Spotify accounts that you add there. The number is limited (check the current limit in the dashboard). A larger number needs an extended quota request, which Spotify gives only to organizations.

The Spotify limit is a second, free lock. It also means: the app is for a small group by design.

## Security Layers

| Layer | Protection |
|---|---|
| Network | No inbound ports. Firewall default deny. |
| Edge | Cloudflare filters DDoS, known bad bots, and applies rate limits. |
| Identity | Cloudflare Access: allow list by email, one-time code, session of 24 hours (or 7 days). |
| Application, defense in depth | The Go server checks the `Cf-Access-Jwt-Assertion` header. Without a valid token: 403. This blocks a request that comes around Cloudflare (for example, through a mistake in the tunnel config). |
| Spotify | OAuth with the redirect URI on the real domain. Development Mode user list. |
| Host | Non-root service user, systemd sandbox, automatic security updates, SSH with key only and only on Tailscale. |
| Secrets | `CLIENT_SECRET` in a root-only environment file, never in git. |

## Code Changes in Bangerid

These are needed before the first deployment. All are small.

1. **Listen address from the environment.** `cmd/server/main.go` listens on `:3000`, which means all interfaces. On the VPS it must be `127.0.0.1:3000`, so only `cloudflared` can connect. Use `LISTEN_ADDR`, default `127.0.0.1:3000`.
2. **Secure cookies.** `internal/handlers/auth.go` and `middleware.go` set `Secure: false`. On HTTPS this must be `true`, so the browser never sends the Spotify tokens over plain HTTP. Use `COOKIE_SECURE=true` (or set it when `REDIRECT_URL` starts with `https://`).
3. **Server timeouts.** `http.ListenAndServe` has no timeouts. Use an `http.Server` with `ReadHeaderTimeout` (10 s) and `IdleTimeout` (120 s). Do not set `WriteTimeout`, because the `/grid` SSE stream must stay open.
4. **Cloudflare Access JWT check (middleware).** Check the `Cf-Access-Jwt-Assertion` header: signature from `https://<team>.cloudflareaccess.com/cdn-cgi/access/certs`, the `aud` value of the Access application, and the expiry. On failure: 403. Turn it on with `CF_ACCESS_TEAM` and `CF_ACCESS_AUD`. If they are empty (local dev), the check is off. This needs a JWT library (`github.com/coreos/go-oidc/v3` does the key fetch and the check), or about 80 lines with the standard library.
5. **Data directory from the environment.** `data/` is relative. Use `DATA_DIR`, default `data`, so the VPS can use `/var/lib/bangerid`.
6. **Health route.** `GET /healthz` returns 200. For a check after deployment.

Step 4 is optional for the first version, because the tunnel is the only way to the server. It is recommended as the second lock.

## VPS Setup (One Time)

1. Create a Hetzner Cloud account. Create a CX22 server, Ubuntu 24.04, location Falkenstein or Nuremberg. Add your SSH public key at creation (no password login).
2. In the Hetzner Cloud firewall: allow no inbound rules. (Temporary: allow SSH from your IP address until Tailscale works, then remove the rule.)
3. On the VPS:
   - `apt update && apt upgrade`, then install `unattended-upgrades` (automatic security updates).
   - Install Tailscale, run `tailscale up`. From now on, connect with `ssh root@<tailscale-name>`.
   - In `/etc/ssh/sshd_config`: `PasswordAuthentication no`, `PermitRootLogin prohibit-password`.
   - `ufw default deny incoming`, `ufw allow in on tailscale0`, `ufw enable`.
   - Create the user `bangerid` (no login shell) and the directories `/opt/bangerid` and `/var/lib/bangerid`.
4. Buy the domain. Put its DNS in Cloudflare (Cloudflare Registrar does this automatically).
5. In Cloudflare Zero Trust:
   - Create a tunnel, install `cloudflared` on the VPS with the given command (it installs a systemd service).
   - Add a public hostname: `bangerid.example.com` to `http://127.0.0.1:3000`.
   - Create an Access application for `bangerid.example.com`. Policy: "Allow", rule "Emails" with the list of your users. Login method: "One-time PIN".
   - Keep the `/spotify-auth` callback behind Access too. The user has the Access cookie already when Spotify redirects back, so it works.
6. In the Spotify Developer Dashboard:
   - Add the redirect URI `https://bangerid.example.com/spotify-auth`.
   - Add each user under "Users and Access".
7. Create `/etc/bangerid.env` (owner root, mode 600):
   ```
   CLIENT_ID=...
   CLIENT_SECRET=...
   REDIRECT_URL=https://bangerid.example.com/spotify-auth
   LISTEN_ADDR=127.0.0.1:3000
   COOKIE_SECURE=true
   DATA_DIR=/var/lib/bangerid
   CF_ACCESS_TEAM=yourteam
   CF_ACCESS_AUD=...
   ```
8. Create the systemd unit `/etc/systemd/system/bangerid.service`:
   ```ini
   [Unit]
   Description=Bangerid web server
   After=network-online.target
   Wants=network-online.target

   [Service]
   User=bangerid
   EnvironmentFile=/etc/bangerid.env
   WorkingDirectory=/opt/bangerid
   ExecStart=/opt/bangerid/bangerid
   Restart=on-failure
   # Sandbox: the service can write only its data directory.
   NoNewPrivileges=true
   ProtectSystem=strict
   ProtectHome=true
   PrivateTmp=true
   ReadWritePaths=/var/lib/bangerid
   MemoryMax=512M

   [Install]
   WantedBy=multi-user.target
   ```
   Then `systemctl enable --now bangerid`.

## Deployment (Each Release)

A PowerShell script `deploy_server.ps1` on the Windows machine:

1. `go test ./...`
2. Build for Linux: `$env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'; go build -o bin/bangerid ./cmd/server`
3. Copy the binary and `web/` to the VPS with `scp` (over Tailscale) into `/opt/bangerid/`.
4. `ssh <vps> systemctl restart bangerid`
5. `curl` the health route through the tunnel and report the result.

One static binary and one folder. No Docker. A restart takes under one second. The track store in `/var/lib/bangerid` stays.

Docker is not needed: one Go binary has no runtime to package. Add it only if more services come.

## Operations

- Logs: `journalctl -u bangerid -f` (systemd keeps the slog output).
- Backups: enable Hetzner backups (20% of the server price), or copy `/var/lib/bangerid` daily. The data is only a cache of Spotify data and cover colors, so a loss is not critical.
- Updates: `unattended-upgrades` for the OS. `cloudflared` updates itself.
- Add or remove a user: edit the email list in the Access policy, and the Spotify dashboard user list. No deployment.
- Monitoring: Cloudflare analytics shows traffic and blocked requests. An optional free uptime check (for example UptimeRobot) on a public path that Access bypasses is not needed for a private app.

## Load and Abuse Limits

- Cloudflare blocks unknown visitors at the edge. They cost the VPS nothing.
- Allowed users are known people. The Go server is fast (stored grid in under 50 ms), so a CX22 is far more than enough.
- `MemoryMax=512M` in systemd stops a fault from using all the RAM.
- Optional: a Cloudflare rate-limiting rule (free plan allows one), for example 100 requests in 10 s for each IP address on `/play` and `/grid`.

## Steps

1. Code changes 1, 2, 3, 5, 6 (environment config, secure cookies, timeouts, data directory, health route).
2. VPS, domain, Tailscale, Cloudflare Tunnel and Access setup.
3. `deploy_server.ps1` and the first release.
4. Code change 4 (Access JWT check in Go).
