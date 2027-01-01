# EasyZFS

<p align="center">
  <a href="README.md">English</a> |
  <a href="README.es.md">Español</a>
</p>

<p align="center">
  <a href="https://easyzfs.cloudless.club"><img alt="Website" src="https://img.shields.io/badge/Website-easyzfs.cloudless.club-blue"></a>
  <a href="https://demo.easyzfs.cloudless.club"><img alt="Live demo" src="https://img.shields.io/badge/Live%20demo-demo.easyzfs.cloudless.club-blue"></a>
  <a href="https://github.com/gnacho/easyzfs/releases"><img alt="Release" src="https://img.shields.io/github/v/release/gnacho/easyzfs"></a>
  <a href="https://github.com/gnacho/easyzfs/actions/workflows/release.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/gnacho/easyzfs/release.yml?branch=main"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/github/license/gnacho/easyzfs"></a>
  <a href="https://ko-fi.com/gnacho"><img alt="Support on Ko-fi" src="https://img.shields.io/badge/Ko--fi-Donate-ff5e5b?logo=ko-fi&logoColor=white"></a>
</p>

<p align="center"><a href="https://demo.easyzfs.cloudless.club"><strong>Try the live demo</strong></a> on <code>demo.easyzfs.cloudless.club</code></p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/hero-en-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="assets/hero-en-light.png">
    <img alt="EasyZFS dashboard showing two pools (raidz1 tank degraded with a rebuild offer, ssd mirror rebuilding at 53%), capacity bars, disk states and scrub status" src="assets/hero-en-light.png" width="800">
  </picture>
</p>

EasyZFS is a ZFS management app that lives **on the NAS itself**: a single
static Go binary that wraps the system commands (`zpool`, `zfs`, `smartctl`,
hwmon sensors), exposes a REST + SSE API and serves an embedded PWA. It runs
24/7 with a minimal footprint and deploys on a Debian LXC + systemd. No
Docker, no appliance OS, no heavy stack.

> **Try the live demo**
>
> See it running without installing anything. Head to **[demo.easyzfs.cloudless.club](https://demo.easyzfs.cloudless.club)** - two sample ZFS pools, realistic mock data, no sign-up required. In demo mode destructive actions are blocked, so you can explore freely.

## Why does this exist?

After years with commercial NAS boxes (first Synology, then QNAP), I ended
up with captive ecosystems running on hardware that aged fast and couldn't
be upgraded. So I moved to an HP mini server running Proxmox, unifying NAS
and homelab in one box. Proxmox has no friendly RAID management UI, so I
tried a TrueNAS VM. Spoiler: it was a mistake. Everything worked, but every
reboot meant containers waiting on a slow TrueNAS boot, it ate RAM, needed
its own maintenance, and orchestrating it with the rest of the stack became
a source of stress. The obvious fix won: drop TrueNAS and import the pools
straight into Proxmox. Managing ZFS by hand taught me the commands, but I
kept missing a small, friendly, minimal web UI for the day to day. I
couldn't find one I liked, so I built it.

## EasyZFS vs TrueNAS CE vs OpenMediaVault

Framing matters: TrueNAS and OMV are complete NAS systems (shares, apps,
VMs). EasyZFS is not trying to be one. It answers a narrower question: what
do you use to manage your ZFS pools? In that category, this is the picture
(full analysis in [docs/easyzfs-vs-plataformas.md](docs/easyzfs-vs-plataformas.md)):

| | EasyZFS | TrueNAS CE | OMV 8 |
|---|:---:|:---:|:---:|
| RAM needed | **tens of MB** | 8 GB (16 recommended) | ~1 GB |
| Runs on | any Linux, VM, 256 MB LXC | its own appliance only | dedicated Debian |
| ZFS is | the whole product | the product | a third-party plugin |
| `zfs rewrite` (real defrag) with UI | ✅ | CLI only | ❌ |
| Pool checkpoint with UI | ✅ | CLI only | ❌ |
| RAID-Z expansion with live progress | ✅ | ✅ | ❌ |
| Disk replacement recommendations (which disk, why, safety holds) | ✅ | ❌ | ❌ |
| Push alerts to your phone, zero third parties | ✅ (Web Push) | email/webhooks | email |
| Live zed events + long-op progress (SSE) | ✅ | partial | ❌ |
| SMB/NFS shares, apps, VMs | ❌ (by design) | ✅ | ✅ |

Three points close the case:

1. **It runs where the others cannot.** A 256 MB LXC on any distro is a
   full EasyZFS server. TrueNAS needs 8 GB and the whole machine; OMV needs
   a dedicated Debian.
2. **Alerts that reach your pocket.** Real Web Push to your phone with the
   app closed: quiet hours, severities, ES/EN, no third-party service in
   between. A "degraded disk" notification in 5 seconds beats a historical
   report.
3. **No pivot risk.** EasyZFS does one thing and will keep doing it.
   TrueNAS changed course three times in three years and retired CORE; OMV
   keeps ZFS alive through an extras plugin.

The honest reverse side: no SMB/NFS/iSCSI shares, no apps or VMs, and
TrueNAS wins on granular RBAC, enterprise auditing, replication maturity
and community. If you need a full NAS, use TrueNAS. If you need to control
ZFS on any Linux with 50 MB of RAM and one binary, EasyZFS is the only
tool in its category.

## Why this stack?

- **Go, single static binary**: a 24/7 daemon on a small LXC: ~12 MB,
  minimal RSS, no runtime to maintain, an upgrade is swapping one file.
- **`modernc.org/sqlite` (pure Go)**: keeps `CGO_ENABLED=0` so the binary
  is fully static and needs no C toolchain on the NAS. Only a small set of Go
  dependencies, on purpose.
- **Collectors + cache, never CLI from HTTP**: collectors poll
  `zpool`/`smartctl`/sensors into an in-memory cache and publish SSE;
  handlers only read the cache. The UI stays instant no matter how slow
  the disks are.
- **systemd + limited sudoers, no Docker**: the service runs unprivileged
  and elevates only the whitelisted binaries (`zpool`, `zfs`, `smartctl`…).
  Docker would add a layer without adding anything here.
- **React + Vite embedded PWA**: the UI shell (theme, i18n, settings) is
  shared with my other apps, so fixes land everywhere at once.

## Features

- Pools, datasets, snapshots, disks (SMART), temperatures, live over SSE
- Scheduled jobs: snapshots, scrubs, SMART tests (`easyzfs-auto-YYYYMMDD-HHMM`
  with the job id appended, `-j<id>`, and per-job retention: each job only
  prunes snapshots it created itself, so hourly/daily/weekly tiers on the same
  dataset work, and a hand-made name is safe even if it starts with the prefix)
- System tasks view: systemd timers + cron (read-only)
- Physical-disk inventory filter: zvols, loop, eMMC boot partitions and
  other pseudo-devices are hidden; eMMC/USB without SAT report SMART as
  "unknown"
- Multi-user auth (argon2id, roles admin/viewer), HMAC-SHA256 session
  cookies
- Audit log for every mutating action; destructive ops require
  `{"confirm":"<name>"}`
- Web Push alerts (pool capacity, DEGRADED/FAULTED, scrub errors, disk
  temperature, SMART warnings); see [Push notifications](#push-notifications)
- Demo mode (`DEMO=1`): realistic mock data, all mutations return 403, so
  it's safe to show off
- Optional MCP endpoint for AI assistants (`EASYZFS_MCP_ENABLED=1`); see
  [AI assistants](#ai-assistants-mcp)
- PWA: installable, dark/light theme, i18n es/en/auto
- Embedded SQLite (WAL) for users, sessions, settings, alerts, series and
  job history

## Screenshots

**Pools:** topology, health, rebuild offer when a free disk is detected**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-pools-en-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="assets/screenshot-pools-en-light.png">
  <img alt="Pools view showing the raidz1 tank pool degraded with a free-disk rebuild banner, member disks with temperatures, and the ssd mirror rebuilding" src="assets/screenshot-pools-en-light.png" width="800">
</picture>

**Disks:** SMART health, temperatures and power-on hours per physical disk**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-disks-en-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="assets/screenshot-disks-en-light.png">
  <img alt="Disks table listing model, serial, size, temperature, SMART health and pool for each physical disk, with one disk warning about reallocated sectors" src="assets/screenshot-disks-en-light.png" width="800">
</picture>

**Settings:** theme, accent, users, push notifications and backups**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-settings-en-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="assets/screenshot-settings-en-light.png">
  <img alt="Settings page with appearance options, accent color, density, profile and language cards" src="assets/screenshot-settings-en-light.png" width="800">
</picture>

## What to expect

EasyZFS is a personal project, built for my own homelab and released as
free software (AGPL-3.0). It is and will always be free. I can't dedicate
full time to it: it evolves at my pace, following my own needs first, and I
may be slow to answer issues. With contributions or support it might grow
faster, but I can't promise anything. It works, it runs 24/7 in production
at my home, and every release is tested there first: if I'm not using it
myself, it doesn't ship.

## Installation

Requirements: Linux (x86_64 or arm64) with systemd and ZFS, root access.

Interactive installer (downloads the latest release binary for your arch
and installs everything):

```bash
curl -fsSL https://raw.githubusercontent.com/gnacho/easyzfs/main/deploy/install.sh | bash   # (recommended)
```

`deploy/install.sh` automates everything: detects the distro, installs ZFS
+ smartmontools if missing, creates the service account (or root mode with
`--root-mode`), writes `/etc/easyzfs/env` and the systemd unit, and verifies
startup. Supports `--binary`, `--source`, `--port`, `--yes`
(non-interactive), `--no-auto-update` (skip the weekly auto-update timer,
useful when another tool manages upgrades), `--uninstall` and `DRY_RUN=1` for
a no-changes rehearsal. Without `--auto-update` or `--no-auto-update`, a new
install turns the weekly auto-update on, and a reinstall keeps whatever the
host already has, so the installer can run again from another tool without
changing it. You can switch it off in *Settings → Updates*. After each update
the service has to come back up on the new version, and if it doesn't, the
previous binary is put back automatically and that release is skipped until a
newer one is published. [Read it before
running](deploy/install.sh): it's plain shell.

```bash
bash deploy/install.sh --binary ./easyzfs --yes
```

<details>
<summary><strong>Manual installation</strong></summary>

```bash
install -m 0755 easyzfs /usr/local/bin/easyzfs
useradd -r -s /usr/sbin/nologin easyzfs || true
install -d -o easyzfs -g easyzfs /var/lib/easyzfs
install -m 0644 deploy/easyzfs.service /etc/systemd/system/easyzfs.service
install -m 0440 -o root -g root deploy/easyzfs.sudoers /etc/sudoers.d/easyzfs
visudo -cf /etc/sudoers.d/easyzfs   # validate syntax
# root helpers: confined system tasks + zfs/zpool in the host mount namespace
install -d -m 0755 /usr/local/libexec
install -m 0755 deploy/easyzfs-sysd deploy/easyzfs-hostns /usr/local/libexec/

# /etc/easyzfs/env (chmod 600, root:easyzfs 640):
#   SESSION_SECRET=<long-random-string>
#   ADMIN_PASSWORD=<first boot only; if unset, one is generated and logged once>
#   LISTEN_ADDR=127.0.0.1:8080   # recommended if Nginx Proxy Manager lives on the same host
#   DB_PATH=/var/lib/easyzfs/app.db
#   COOKIE_SECURE=1        # once NPM serves SSL (Secure cookie)

systemctl daemon-reload && systemctl enable --now easyzfs
journalctl -u easyzfs -f   # first boot: note the bootstrap password if generated
```

</details>

### Privileges: limited sudoers (recommended) or conscious root

The backend needs to run a handful of binaries as root (`zpool`, `zfs`,
`smartctl`, `lsblk`, `crontab` (only to read root's crontab
for the Tasks view), plus `udisksctl`/`hdparm` to power down free disks).
Editing system task schedules and migrating cron entries to systemd timers
goes through a confined root helper (`/usr/local/libexec/easyzfs-sysd`)
that only accepts three validated operations (`cron-set`, `timer-set`,
`cron-to-timer`) on whitelisted files. The service never gets free write
access to `/etc/cron*` or `/etc/systemd`. `zfs` and `zpool` run through
`/usr/local/libexec/easyzfs-hostns`, a helper that only accepts those two
commands and re-executes them in the host mount namespace: the unit runs with
its own namespace (`ProtectSystem=full`, `ProtectHome`, `PrivateTmp`), and
without it a dataset created from the UI is mounted only inside the service,
so the host sees `mounted=no`. `executil` decides automatically:
if the process does **not** run as root, it prepends `sudo -n` to every
command; as root it runs them directly. Override with `EASYZFS_SUDO=0|1`
(default: auto). Two deployment options:

**Option A: `easyzfs` user + limited sudoers (recommended).** The service
runs unprivileged and can only elevate those binaries. This is the bundled
`easyzfs.service` setup (which is why it does **not** set
`NoNewPrivileges=yes`: sudo needs the setuid bit). Install
`deploy/easyzfs.sudoers`:

```
easyzfs ALL=(root) NOPASSWD: /usr/sbin/zpool, /usr/sbin/zfs, /usr/sbin/smartctl, /usr/bin/lsblk, /usr/bin/crontab -l, /usr/sbin/hdparm -y /dev/*, /usr/bin/udisksctl power-off -b /dev/*, /usr/bin/dd if=/dev/* of=/dev/null bs=1M count=2048, /usr/local/libexec/easyzfs-sysd, /usr/local/libexec/easyzfs-hostns
```

`crontab`, `hdparm`, `udisksctl` and `dd` are pinned to the exact arguments
the code uses (read-only crontab listing; disk standby/power-off; a bounded
read of a device to blink its activity LED), so they cannot be abused as a
root code-execution path.

Note what is **not** on the list: no shell interpreter and no `ssh`.
Authorising either would be equivalent to `NOPASSWD: ALL`, since `bash -c`
takes arbitrary code and `ssh -o ProxyCommand=...` runs an arbitrary local
command. The replication pipeline therefore runs its shell unprivileged and
elevates the `zfs` commands inside it, and `ssh` is never elevated: its key
lives under the service user's own data directory.

**Option B: conscious root.** Change `User=easyzfs`/`Group=easyzfs` to
`User=root` in the unit (or set `EASYZFS_SUDO=0` with another sufficiently
privileged user). A conscious, documented choice for an appliance whose
purpose is administering the system, but it grants far more than option A.

If a proxy sits in front (NPM/Caddy), SSE already sends
`X-Accel-Buffering: no`; in nginx also add `proxy_buffering off` for
`/api/events`.

> **Nginx Proxy Manager on the same host**: use
> `LISTEN_ADDR=127.0.0.1:8080` so the backend is only reachable through
> NPM, and `COOKIE_SECURE=1` once NPM serves SSL.

## Configuration

The service reads `/etc/easyzfs/env`:

| Var | Default | Description |
|---|---|---|
| `LISTEN_ADDR` | `:8080` | Listen address |
| `DB_PATH` | `/var/lib/easyzfs/app.db` | SQLite DB path |
| `SESSION_SECRET` | *(ephemeral)* | HMAC secret for sessions (set it in production) |
| `ADMIN_PASSWORD` | *(generated)* | First admin password (bootstrap) |
| `DEMO` | - | `1` = demo mode (mock + mutations blocked) |
| `MOCK` | - | `1` = mock collectors |
| `COOKIE_SECURE` | - | `1` = Secure cookie (behind TLS proxy) |
| `EASYZFS_MCP_ENABLED` | - | `1` = MCP endpoint for AI assistants at `/mcp` |
| `EASYZFS_MCP_RATE_PER_MIN` | `60` | Per-IP rate limit for `/mcp` requests |
| `EASYZFS_SUDO` | auto | `1`/`0` forces or disables `sudo -n` on zpool/zfs/smartctl/lsblk/crontab |
| `EASYZFS_EMBED_ORIGIN` | - | Origin (or several, separated by spaces) allowed to embed the web UI in an iframe. When set, `frame-ancestors` is sent for those origins and `X-Frame-Options` is not. Unset: embedding is denied. See "Embedding the web UI in another panel" |
| `EASYZFS_BASE_PATH` | - | Base path the app is served under in ProxMenux integrated mode (for example `/plugins/easyzfs`). Requires `EASYZFS_PLUGIN_SECRET` |
| `EASYZFS_PLUGIN_SECRET` | - | Hex HMAC key (64 characters) that signs the ProxMenux Monitor identity headers in integrated mode |
| `RETENTION_DAYS` | `30` | Days of raw samples kept before they are rolled up into a daily average, 1-1825 (nightly, 03:30). The daily average is kept for 5 years, so changing this does not shorten the history the charts show |
| `EASYZFS_SENSORS_INTERVAL` | `30` | Disk temperature read interval in seconds, 1-86400. On drives where reading the temperature resets the spin-down timer, the kernel's own `drivetemp` documentation says to use an interval larger than twice the spin-down timeout, or affected drives never spin down |
| `EASYZFS_ZPOOL_INTERVAL` | `10` | Full collection interval in seconds, 1-86400, while the web UI is open |
| `EASYZFS_ZPOOL_ALERT_INTERVAL` | `60` | Health/alert heartbeat interval in seconds, 1-86400, while the UI is closed |
| `EASYZFS_ZPOOL_IDLE_INTERVAL` | `300` | Full collection interval in seconds, 1-86400, while the UI is closed |
| `VAPID_PUBLIC_KEY` | - | Web Push public key (installer-generated) |
| `VAPID_PRIVATE_KEY` | - | Web Push private key (server only; push disabled if missing) |
| `VAPID_SUBJECT` | `mailto:easyzfs@localhost` | VAPID contact (`mailto:`, required by Safari) |

Restart after changes: `sudo systemctl restart easyzfs`.

When `deploy/install.sh` runs again over an existing installation it rewrites the file with the variables it manages (listen address, database, secrets, VAPID keys and `DEMO`) and keeps the rest as they were, so optional settings you added by hand, such as `COOKIE_SECURE`, `EASYZFS_MCP_ENABLED` or `EASYZFS_EMBED_ORIGIN`, survive a reinstall.

### Embedding the web UI in another panel

Set `EASYZFS_EMBED_ORIGIN` to the origin of the page that embeds EasyZFS (one origin, or several separated by spaces, for example `https://panel.example.com:8443`). Responses then carry `frame-ancestors` for those origins and drop `X-Frame-Options`, so the interface can be embedded from those origins and only from those. Without the variable, embedding stays denied.

The session cookie uses `SameSite=Lax`, so the browser only sends it inside the embedded page when the embedding page is on the same site as EasyZFS: the same registered domain and the same scheme. `https://panel.example.com` embedding `https://nas.example.com:8080` works. A page on another site gets the login screen and cannot sign in. In that case serve both from the same site, or embed EasyZFS through a reverse proxy on the embedding origin.

## AI assistants (MCP)

EasyZFS can expose a local [MCP](https://modelcontextprotocol.io/) endpoint
for AI assistants. It is disabled by default and is read-only:

1. Add `EASYZFS_MCP_ENABLED=1` to `/etc/easyzfs/env` and restart the service.
2. Create a read-only API key in **Settings → API keys**.
3. Point your MCP client at `http://<host>:8080/mcp` and send the key as
   `Authorization: Bearer ez_...`.

The endpoint never accepts the browser session cookie. The first tool set is
read-only and answers from the collector caches: `server_status`,
`list_pools`, `pool_health`, `list_datasets`, `list_snapshots`, `list_disks`
and `alerts`. `/mcp` is rate-limited per IP, 60 requests/minute by default,
tunable with `EASYZFS_MCP_RATE_PER_MIN`.

OpenCode example:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "easyzfs": {
      "type": "remote",
      "url": "http://127.0.0.1:8080/mcp",
      "oauth": false,
      "headers": {
        "Authorization": "Bearer {env:EASYZFS_MCP_TOKEN}"
      }
    }
  }
}
```

Set `EASYZFS_MCP_TOKEN` to the read-only API key shown once in Settings.

## Demo and mock modes

- `DEMO=1`:realistic mock data (pools `tank`/`ssd`, 7 disks, a
  live-progressing scrub over SSE) and **all mutations return 403
  `demo_mode`**.
- `MOCK=1`:same mock data but mutations try to run the real commands
  (they will fail without ZFS). For frontend development without a ZFS
  host.

## Push notifications

EasyZFS can send **Web Push** alerts to your phone/browser **with the app
closed** (pool capacity, DEGRADED/FAULTED pools, scrubs with errors, disk
temperature, SMART warnings). With the app open you already get them live
over SSE. Push is only for closed-app devices; critical alerts
always notify.

- **VAPID keys**: the installer generates them automatically on first
  install (`easyzfs -generate-vapid`) and stores `VAPID_PUBLIC_KEY`,
  `VAPID_PRIVATE_KEY` and `VAPID_SUBJECT` in `/etc/easyzfs/env`. Reinstalls
  keep the existing keys (regenerating them would invalidate every
  subscription). Without keys the server simply starts with push disabled.
- **HTTPS required**: Web Push only works on secure contexts. `localhost`
  works as-is; for remote access put EasyZFS behind Nginx Proxy Manager
  with SSL.
- **iOS/iPadOS**: push requires the PWA installed on the Home Screen
  (Share → "Add to Home Screen"), then enable alerts from Settings.
- Enable them per device in **Settings → Push notifications**.

## Job schedule format

`hourly@:15` · `daily@06:00` · `weekly:sun@03:00` · `monthly:1@02:00`
(NAS local time; monthly accepts days 1-28).

## Architecture

```
main.go                 wiring: config → db → collectors → scheduler → hub → HTTP
internal/
  config/               env → validated struct
  db/                   SQLite (modernc.org/sqlite, WAL, busy_timeout) + migrations
  settings/             settings (single JSON row) and alert thresholds
  users/                multi-user, argon2id passwords, admin bootstrap
  auth/                 HttpOnly cookie sessions token|HMAC-SHA256 + role middleware
  collectors/           zpool / smart / sensors / schedsys / maintenance / mock (in-memory cache)
  actions/              real ZFS operations (whitelists, confirm, audit_log)
  scheduler/            snapshot/scrub/smart jobs with custom schedule format
  alerts/               thresholds (capacity, temp, SMART, scrub) → alerts table + SSE
  hub/                  SSE broker (25s heartbeat, X-Accel-Buffering: no)
  httpapi/              REST handlers (read cache, NEVER run CLI)
  mcp/                  MCP endpoint for AI assistants (Bearer-only, read-only tools)
  model/                API contract types
  executil/             defensive exec.CommandContext with timeout (auto sudo -n if not root)
```

HTTP handlers **read the collectors' cache**; they never run system
commands. Long operations (scrub, resilver, SMART tests) are launched as
actions and their progress is observed via the corresponding collector,
which publishes SSE events.

## API contract

See [`docs/api-contract.md`](docs/api-contract.md). Summary:
`easyzfs_session` cookie auth; errors `{"error","message"}`; destructive
ops need `{"confirm":"<name>"}` and are recorded in `audit_log`; under
`DEMO=1` mutations return 403 `demo_mode`.

## Build

Requirements: Go 1.23+, Node 20+ (only if rebuilding the front).

```bash
go mod tidy        # go.sum is committed; tidy only if deps change
make build         # = web (vite) + CGO_ENABLED=0 go build -o easyzfs .
```

Go dependencies (kept to 2 on purpose):

- `modernc.org/sqlite`:pure-Go SQLite driver: enables `CGO_ENABLED=0`
  (static binary, no C toolchain needed on the NAS).
- `golang.org/x/crypto`:`argon2.IDKey` for password hashes (stdlib has
  no argon2).

## Docs

- [EasyZFS vs TrueNAS CE vs OpenMediaVault](docs/easyzfs-vs-plataformas.md): an honest comparison of ZFS control features.
- [ZFS defrag (`zfs rewrite`) and roadmap comparison](docs/easyzfs-comparativa-roadmap.md).
- [API contract](docs/api-contract.md).

## Changelog

### v2.10.4

Six fixes, all of them reported by an audit of the snapshot, replication, push
and installer paths. Two can lose data that you asked to keep, so this one is
worth not sitting on.

**Fixes**

- A new snapshot job could delete the snapshots kept by a deleted one. Automatic
  snapshots carry the id of their job in the name and each job prunes only its
  own, but the `jobs` table had no `AUTOINCREMENT`, so SQLite handed the id of
  the last deleted job to the next one created, and that new job applied its own
  retention to snapshots it had never taken (#551). Ids are not reused any more,
  and on top of that a job refuses to prune a snapshot older than itself, which
  also covers a fresh install or an imported backup, where the ids can still
  coincide.
- Replication never recovered on its own if the first full send was cut by the
  network or a reboot: the destination kept a partial receive that only the
  incremental path knew how to clear, so every later run failed with `contains
  partially-complete state`, `force_full` included. The only way out was running
  `zfs receive -A` by hand (#556). It now clears that state itself, and only
  when the resume token says the partial receive came from this job. If it came
  from anywhere else, the job stops and tells you the command rather than
  touching data it does not own.
- A failed `zfs bookmark` left replication without an incremental base, so the
  job either stayed stuck or, with `force_full`, destroyed the destination and
  sent everything again even though both sides still shared a snapshot (#557).
  The copy is already at the destination when the bookmark is written, so a
  failure there no longer fails the job: the next incremental continues from the
  snapshot. With three or more jobs on one source, each one also pruned the
  replication snapshots of the others, which could take away the base they
  needed. Each job now keeps its own.
- Reinstalling as a normal user with `sudo` reset the configuration. The
  environment file belongs to root with mode 600, and the installer wrote it
  with `sudo` but read it without, so it took the machine for a new install and
  regenerated `SESSION_SECRET`, `WEBHOOK_SECRET` and the VAPID keys, losing
  sessions and push subscriptions (#559). It also keeps the listen address now:
  reinstalling cannot open a panel to the whole network when it was listening on
  127.0.0.1 only.
- An alert now goes out to every push subscription at the same time. One slow
  endpoint, or one asking for a retry, used to hold up the rest, and the quiet
  hours queue behaved the same way. `Retry-After` is still honoured, capped at
  ten minutes, because the endpoint is set by each user's browser.
- Migrating a cron line whose fields are separated by tabs or several spaces
  created a broken timer, silently: the user and the command ended up shifted
  (#554).
- Event streams stayed open after logging out. The stream lasts hours and the
  session was only checked when it opened, so it kept delivering until the
  browser closed it. It is now revalidated on every heartbeat.
- Enabling browser notifications in ProxMenux integrated mode answered `500`
  with `FOREIGN KEY constraint failed` underneath: in that mode the identity
  comes signed by the Monitor and no row is created in `users`, which is what
  the subscriptions reference (#562). Push is not offered there any more, and
  the settings page says why. Keeping accounts EasyZFS does not manage would be
  worse than doing without browser notifications in that mode, where alerts
  still go out through the other channels.

### v2.10.3

One fix, cut on its own because it breaks replication for anyone arriving from
2.9.x.

**Fixes**

- The first incremental of every replication job failed after upgrading from
  2.9.x: the legacy `#ezrepl-last` bookmark was never detected. OpenZFS does not
  list a dataset's own bookmarks unless the listing is given `-d 1`, so
  `sourceBookmarks()` came back empty and the job had nothing to continue from.
  It fell back to a full send or stopped, depending on the job (#539). Reported
  and diagnosed by @javilopezalarcon, who also suggested the fix. Anyone who
  worked around it with `zfs bookmark <ds>#ezrepl-last <ds>#ezrepl-last-jN` can
  leave that bookmark where it is: it does no harm now.

Everything else since 2.10.2 is build plumbing that does not reach the product:
Dependabot keeps the repository current, both workflows read the Go version from
`go.mod` instead of pinning it twice, and coupled dependency families now arrive
as one upgrade rather than one package at a time.

### v2.10.2

Fixes from the issue backlog, plus a review of all of them before release. Acknowledging an alert now lasts, errors follow the interface language, and an admin can unlock a user who lost their second factor.

**Behaviour changes**

- **Acknowledging an alert silences it until the condition clears (#368)**: a pool that stays DEGRADED no longer comes back with a new notification on the next pass. It notifies again if it gets worse (a higher level, or a pool or disk changing state) or if the condition clears and returns. One-off events with no "cleared" signal (new disk errors, a scrub with errors, ZED events) are not silenced. Alerts acknowledged before this version count as cleared.
- **The demo button on the login page is off by default, and turned off once on existing installations (#514)**. It can be turned back on with `PUT /api/settings`. The automatic update switch moves to the right of the admin bar.
- **API changes**: `GET /api/snapshots/diff` returns at most 10,000 entries and sets `X-Diff-Truncated: true` when there were more; an empty diff is `[]` instead of `null` (#375). `GET /api/users` includes `totp_enabled` (#216).

**New**

- An admin can remove another user's two-step verification from Settings > Users, for someone who lost both the authenticator and the recovery codes (#216).
- API errors are shown in the interface language. The SMART badge tooltip too (#222).

**Fixes**

- A stored password hash with out-of-range argon2 parameters could crash the service with an out-of-memory error. Those hashes are now rejected (#234).
- A database error while draining the push queue no longer sends half of it or drops entries queued during the send (#219).
- Settings mounted the update check twice (#231).
- The "update applied" notice could show for a version that was not the one running (#397).
- A pool recreated with the same name no longer inherits the old pool's history (#410).
- Comparing two snapshots with millions of changes no longer holds the whole output in memory (#375).
- A disk that went from DEGRADED to FAULTED or REMOVED did not notify, because all those states share the same level. A pool back to ONLINE also clears its disks' state alerts, so a replacement disk that reuses the name is not silenced.

### v2.10.1

Three small fixes on top of v2.10.0. If you are upgrading an existing installation, the v2.10.0 upgrade note still applies: run `deploy/install.sh` once so the helpers, including the weekly auto-update script, are the new ones.

- **Datasets only offer the actions ZFS would accept (#490)**: Mount or Unmount depending on the mount state, Promote only on clones, no Delete or Rename on a pool's root dataset, and Rewrite only on a mounted dataset. `GET /api/datasets` now includes `mounted` and `origin`.
- **The usage bar follows the capacity thresholds in Settings (#453)**: the pool card bar and the dashboard capacity meter used a fixed 80/90 % while the alerts used the configured thresholds. `GET /api/pools` and `GET /api/overview` now include `cap_warn_pct` and `cap_crit_pct`.
- **A scan that starts and finishes between two collections now updates the views (#463)**: Pools and the dashboard kept the previous scan's date and error count until a reload.
- The v2.10.0 notes now include the upgrade note for existing installations (#506).

### v2.10.0

A deep maintenance release: more than a hundred fixes since v2.9.37, a weekly auto-update that rolls back on its own, and an in-app changelog.

**Upgrade notes**

- **Auto-update is on by default (#436)**: once a week EasyZFS installs the latest release, checks that the service answers and goes back to the previous binary if it does not; a release that failed is skipped until a newer one is out. A switch in Settings turns it off.
- **The root helpers now ship inside the binary (#303, #304)** and are synced on every update, including the weekly one (#317). Settings warns when the helpers on disk do not match the running version.
- **Existing installations: run the installer once after updating.** The update to 2.10.0 is carried out by the scripts already on disk, and those predate the sync, so the helpers stay as they were, including the weekly auto-update script. Until you run `deploy/install.sh` again over the installation, the weekly update keeps installing without the health check and failback, and Settings shows the helpers as outdated or missing. Running it again keeps the database, your settings and your auto-update choice (#169).
- **Browser mutations from another site are rejected (#389)**: requests with `Sec-Fetch-Site: same-site` or `cross-site` get `403 csrf`. Scripts and other non-browser clients are not affected, and integrated mode is exempt.
- **API changes**: regenerating 2FA recovery codes is `POST /api/me/2fa/recovery` (was a GET, #346); disabling or regenerating 2FA requires the second factor (#379); `PUT /api/channels/webhook` without `url` keeps the current webhook, `""` clears it (#502); concurrent backup imports get `409 import_in_progress` (#501).

**New**

- Weekly auto-update with health check and failback, with a switch in Settings (#436).
- Per-device READ/WRITE/CKSUM error counters in the pool topology (#257).
- Alerts for disk errors that are happening now, not for the running total (#275), and for failed scheduled jobs and replications (#473).
- ZFS event alerts can be turned off in three groups (#455).
- Replication prunes its `ezrepl-*` snapshots on the destination by retention (#475).
- Telegram forum topics via an optional `message_thread_id` (#211).
- Configurable disk temperature interval (#331).
- In-app changelog with live demos, and a website tile in About (#439).

**Alerts and notifications**

- A FAULTED pool raised no alert (#224), and the ZFS event collector produced none either (#262, #327, #357, #359, #367).
- An alert that escalates (#366), or that clears and comes back (#399), is notified again; repeated scrub/resilver events and a vdev that fails again too (#457). An active alert no longer falls off the list (#247).
- Webhook retries do what they say (#233) and the URL stays out of the DLQ and the journal (#394); the URL is no longer served to non-admins (#342).
- Email goes to every recipient (#323), the plain-text body uses `text/template` (#350), SMTP `tls` is implicit TLS and `starttls` is mandatory (#425), and swapping the mailer is race-free (#363).
- ntfy JSON goes to the root URL and syslog is sent as notice (#423); Web Push no longer follows redirects (#372) and uses a stable Topic (#427).

**Pools, disks and readings**

- Temperatures no longer go to the wrong disk (#249, #272), and live temperatures reach by-id and partition vdevs (#498).
- Real last-scrub date (#253), scan progress per ZFS version and paused scrubs (#277), abbreviated scrub error counts (#459), finished resilvers in text status (#461), TRIM status visible at last (#283).
- Vdevs classified by type and class (#221), auxiliary vdevs read correctly (#261), RAID-Z expansion attaches by by-id path (#471), the "new disk not smaller" guard works (#282).
- SMART: logs read under the keys `smartctl` emits (#264), CRC growth blamed on the right disk (#251), a failed read no longer turns lifetime CRC into new errors (#465).
- Mounted disks, btrfs included, are no longer offered as free or allowed to be powered off (#285, #377, #392); create pool no longer offers disks in use (#487).
- ARC hit ratio of the sampling interval (#337), last throughput kept when `zpool iostat` fails (#467), kernel features gated on the loaded module version (#469).

**Snapshots, replication and scheduled tasks**

- Snapshot retention is per job and bounded (#226, #396), and pruning only deletes snapshots the scheduler created (#238).
- Replication: job identity for snapshots and bookmarks (#228), the SSH key is rebuilt instead of failing forever (#245, #387), `force_full` only destroys the destination on real divergence (#407), and a missing destination is recreated instead of getting stuck (#409).
- One run per job at a time (#352), and a task colliding with the same operation in progress is skipped, not failed (#477).
- cron: editing a schedule no longer leaves a runnable copy in `/etc/cron.d` (#291, #431), migrations keep the schedule, the shell and backslashes (#293, #297, #302, #412), and schedules cron refuses are rejected (#306).
- systemd timers: the calendar is read from the right property (#266) and timestamps carry their time zone (#287).
- `zfs diff` paths (#280) and the root dataset snapshot is no longer always recursive (#483).

**Security**

- Commands are only elevated when the sudoers allows them (#236), and the root helper rejects paths outside `/etc/cron.d` and control characters (#300, #381).
- Login rate limiting can no longer be bypassed (#340, #344, #351); own password change is rate limited and audited (#383); recovery codes work on the 2FA step (#414).
- Changing the key of an encrypted dataset checks the current passphrase first (#418).
- The activity log records API keys, channels, updates and 2FA (#370).

**Robustness**

- Command timeouts are enforced, with sudo too (#243, #420, #335).
- Backups: imports EasyZFS could not start with are rejected (#385), systemd restarts after an import (#313), overlapping imports can no longer install an unverified database (#501), a second backup in the same second keeps the first (#405).
- Updates: rollback actually exists (#230), a failed apply drops `.pending-apply` (#416), and an open wizard follows an update already in progress (#452).
- Settings reject out-of-range values (#319) and channel/settings saves no longer overwrite each other (#502).
- Series and maintenance: no raw purge after a failed rollup (#355), the raw/daily boundary comes from the data (#325, #218).

**Web interface**

- Views, modals, Settings and the dashboard show load errors with Retry instead of a blank page or an endless spinner (#441, #445, #479, #481, #489).
- Rejected saves in Settings and push preferences are reverted (#494, #496); a mistyped dataset quota is rejected (#485); the 2FA panel no longer reports 2FA as off when the request fails (#492).
- Only an `unauthorized` 401 ends the session (#447), and views reload after an SSE reconnect (#450).
- Login tells rate limiting and an expired 2FA step apart (#443); Datasets shows mount, unmount and promote errors (#438).

### v2.9.37

- **Repeated TOTP codes are rejected during sign-in and when enabling 2FA (#199, CWE-294)**: a TOTP code could be replayed within its 30 s validity window because nothing tracked which codes had already been accepted. Each account now remembers the last code consumed and refuses to accept it again until the time step moves on.
- **Opening the 2FA panel no longer invalidates existing recovery codes (#207)**: the panel re-fetched status every time it was shown and that call regenerated the recovery codes as a side effect, unlike the explicit "Regenerate" button, which asks for confirmation. Checking 2FA status no longer touches the codes.
- **Replication: a failed run no longer leaks an orphan snapshot (#196)**: when a replication run failed after taking its snapshot, the temporary `ezrepl-*` snapshot on the source stayed behind forever. It is now cleaned up whenever the run does not complete.
- **A pool recreated with the same name no longer inherits stale state (#197)**: autotrim, compressratio and TRIM state could briefly show the values of the destroyed pool it replaced, because they were keyed only by name. They are now keyed by pool GUID as well, so a new pool starts clean.
- **A missing pool is only offered for import when `zpool import` actually finds it (#195, thanks @MacRimi)**: a pool could be shown as importable from the exports table even after it had been destroyed outside EasyZFS. The import list now cross-checks `zpool import` before offering a pool.
- **Pool autotrim, checkpoint, compression ratio and TRIM state no longer drop to zero between reads (#194)**: these values have a TTL and are now kept per pool across collector passes; checkpoint detection also moved to `zpool status`'s `checkpoint_stats.state`, which is reliable on OpenZFS 2.3+, instead of the `checkpoint` property, which is a size, not a flag.
- **Fixed a data race on the backup subsystem's running flag (#201)**: a plain bool read and written from different goroutines without synchronization could report backups as finished while one was still running, or the other way round. It is now behind a mutex.
- **`Check()` no longer breaks the Apply/Rollback concurrency guard (#203)**: the health check reset the "update in progress" flag mid-flight, so an update applied while a check happened to run could lose its own guard against a second apply or a concurrent rollback.
- **`RollupSeriesToDaily` no longer duplicates counts if the process dies mid-rollup (#205)**: the daily rollup inserted the new row and only afterwards deleted the source rows; a crash between the two steps left both the raw rows and the rollup counted. The operation is now atomic.

### v2.9.36

- **Lists show a new pool, dataset or snapshot as soon as the action finishes (#193)**: creating, importing, deleting or changing a pool, dataset, property or snapshot now waits for the collector to refresh the cache before answering (at most 10 s), so the view you are on shows the change without switching pages or reloading. Scheduled snapshot, scrub and trim jobs and replications also refresh before announcing completion, the Datasets view reloads after mount, unmount and promote, and reading `zpool history` moved to its own goroutine so a large history never delays an action.
- **Installer menus no longer draw past their box (#192)**: whiptail opened every menu at 72 columns, and the privileges menu needs about 78. The width now fits the longest option, capped by the terminal size and never below 72.
- **A pool present in `zpool list` is not reported as missing (#190)**: when `known_pools.last_seen_at` cannot be updated (read-only database), the last `zpool list` is enough to keep an imported pool out of the missing banner. In non-root mode the installer now gives existing `app.db` and `backups/` back to the service user, so a first root run no longer breaks the service. On phones, the disk state badge is hidden only for ONLINE vdevs; a faulty one keeps the badge and its buttons wrap to a second line.
- **Dependencies**: vite bumped to 8.4.4 in /web (#191).

### v2.9.35

- **EasyZFS can now run as an integrated ProxMenux plugin (#188)**: installed through the Catalog in integrated mode, the app is served by the Monitor under a base path (`/plugins/easyzfs/`) and listens only on the local address it is given (`PROXMENUX_LISTEN`), so every page, asset, API call and SSE stream lives under that path. It also trusts the signed `X-ProxMenux-*` identity headers instead of its own sign-in, mapping `admin`, `user` and a new read-only `viewer` role (mutations answer 403). The standalone install is unchanged, and the installer keeps the `PROXMENUX_BASE_PATH`, `PROXMENUX_LISTEN` and `PROXMENUX_PLUGIN_SECRET` it received the next time it runs.

### v2.9.34

- **The web UI follows the theme and language of the page that embeds it (#181)**: when the interface runs inside another panel, the first load carries `?proxmenux_theme=light|dark&proxmenux_lang=<code>` and later changes arrive as a `postMessage`. Both are applied to the `system` theme mode and the `auto` language, so the tab matches the page around it. An explicit choice made inside EasyZFS still wins, nothing is stored, and a direct install behaves exactly as before.
- **Embedding is restricted again (#183)**: setting `EASYZFS_EMBED_ORIGIN` removed `X-Frame-Options` and appended `frame-ancestors` without the separator, so the directive never existed and any page could frame the UI. It is now a real directive, and an origin that is not on the list is refused by the browser.
- **The installer no longer asks for kernel headers when the kernel already ships ZFS (#186)**: `zpool version` answering is enough to skip the DKMS step, which on Proxmox meant a failing `apt-get` on PVE 9 and, where the package resolves, about 105 MB of headers per new kernel. Kernels without ZFS keep the headers as before.

### v2.9.33

- **Fresh installs reach the end again (#176)**: the installer downloads `deploy/easyzfs-hostns` in the privileged helpers step, but the file was never committed: a `.gitignore` pattern meant for binaries (`easyzfs-*`) silently ignored it, so `curl | bash` stopped there with a 404. The helper is now in the repository, the ignore is anchored to the root, and a test covers its command whitelist and its `nsenter` call.
- **Public version endpoint (#168)**: `GET /api/public/version` answers without a session and returns only `{"name","version"}`, so another tool can show which version is installed while EasyZFS keeps updating itself. `/api/version` still needs a session, because it also reports paths, load and memory.
- **Yes/no questions behave under whiptail (#178)**: `--defaultyes` is not a whiptail option, so on a host with a TTY the question exited with "unknown option" and was answered "no" without being shown, which silently turned the weekly auto-update off on a fresh install. And when the default was "no", Enter answered "yes", enough to start EasyZFS in demo mode by accident.
- **The weekly auto-update keeps the choice of the host (#169)**: reinstalling no longer turns the timer back on when the user had said no. A fresh install still asks, and `--auto-update` or `--no-auto-update` still win.
- **Reinstalling keeps the optional variables of the environment file (#173)**: `COOKIE_SECURE`, `RETENTION_DAYS`, `EASYZFS_MCP_ENABLED`, `EASYZFS_EMBED_ORIGIN` and the collector intervals survive, and the installer says how many it kept. It only rewrites the ones it manages.
- **The web UI can be embedded from a configured origin (#172)**: set `EASYZFS_EMBED_ORIGIN` in `/etc/easyzfs/env` to one or more origins and responses carry `frame-ancestors` for them without `X-Frame-Options`. The default stays `DENY`. One limit: the session cookie is `SameSite=Lax`, so the session only sticks when the embedding page is on the same site.
- **The installer no longer exits with code 64 after a correct install (#170)**: on hosts whose `hostname` has no `-I` option, such as Arch, the summary failed under `set -euo pipefail`. It now falls back to `127.0.0.1` and exits with 0.

Thanks to @MacRimi, who found all of this while preparing EasyZFS as the first ProxMenux plugin.

### v2.9.32

- **Datasets created from the UI are now mounted on the host (#166)**: the service runs inside its own mount namespace (`ProtectSystem=full`, `ProtectHome`, `PrivateTmp`), so `zfs create` mounted the new dataset only inside it and the host reported `mounted=no` with an empty directory. `zfs` and `zpool` now run through `deploy/easyzfs-hostns`, a helper that only accepts those two commands and executes them in the host mount namespace. `EASYZFS_HOSTNS=0` disables it.
- **Datasets prepared for sharing (#166)**: new option when creating a dataset that sets `acltype=posixacl` and `xattr=sa`, so Samba, NFS or a container sharing a folder no longer fails with `Operation not supported` and stops needing `chmod 777`.
- **Temperature thresholds per disk type (#166)**: disks are classified as HDD, SSD or NVMe and each class has its own warning and critical limits (defaults 60/65, 70/75 and 80/85 °C, editable in Settings). An NVMe during a scrub no longer alerts while a hot HDD stays silent.
- **Optional weekly auto-update (#166)**: `--no-auto-update` skips the timer and removes leftovers from a previous install, which matters when another tool runs the installer. Without flags the installer asks.
- **Language fallback goes to English (#166)**: any browser language other than Spanish now gets the English UI instead of Spanish.
- **Installer fixes**: the `curl | bash` path downloads the root helpers and the update script instead of assuming a cloned repo, `--uninstall` removes the auto-update units and `/opt/easyzfs`, `relatime` is set through its own property, and `confirm` no longer returns the default inverted under `--yes`.

### v2.9.31

- **Dev and preview builds no longer claim to be up to date (#155)**: any prerelease version (or a dev build) now shows an amber notice linking to the latest release instead of the green up-to-date state. A release older than the current build is never offered for install. New `make preview` target tags preview binaries as a prerelease of the next patch version (`2.9.31-alpha.<sha>`), so previews stop sorting above every stable release.
- **Update wizard notes get a title and a release link (#158)**: the notes box now has a title and a "View on GitHub" link, plus localized Current/Available labels.
- **Security**: vite bumped to 8.3.6 in /web, clearing six dependabot alerts (#160).


### v2.9.30

- **Users list refreshes after mutations (#98)**: creating or deleting a user in Settings updates the list immediately; it used to stay stale until you left the view.
- **Pull-to-refresh guarded inside dialogs (#64)**: scrolling or pulling inside a modal on mobile no longer reloads the whole app; pull-to-refresh keeps working on the page.
- **Landing motion polish (#154)**: hover/press transitions, animated lightbox entrance and theme-icon feedback on the public landing site (cosmetic; not part of the binary).

### v2.9.29

- **Power off pool disks from the UI (#113)**: every disk row has a power-off action. For a disk that belongs to a pool, a modal requires typing the device name to confirm (the pool goes DEGRADED while the disk is off), enabling hot-swap replacement without a shell.
- **CRC errors in the disk detail modal (#112)**: recent and stable CRC errors are shown as a highlighted line in the detail modal instead of the health column.
- **Identify out of the table row (#114)**: the identify action now lives in the disk detail modal and the replace dialog, where it is actually useful.
- **Mobile disks without horizontal scroll (#117)**: actions collapse to icons and the info grid stacks size/temp on narrow screens.
- **Long operations keep their output (#151)**: rewrite/replication no longer lose their last output lines when the process exits quickly.
- **Demo**: visits are tracked with GoatCounter injected at runtime, only on the public demo instance (#152).
- **Security**: source-map-js bumped to 1.2.2 in /web (#149).

### v2.9.28

- **Web UI refresh (#148)**: Archivo replaces Space Grotesk as the UI font (JetBrains Mono stays for data), the Dashboard moves to a compact 12-column grid (KPI strip, disk health and performance side by side, pools in parallel, alerts, temperatures and event log in one row), and pool cards show a 30-day usage chart with the current value, delta and range. Status badges and alerts switch to stroke icons with an outline style, and Classic becomes the default theme for new installs (Modern's default accent is now steel instead of violet). Existing theme preferences are kept. Contribution by @gerard-domatix.
- **Fixed**: the demo bar dot keeps its pulse animation after the badge cleanup (#148 follow-up).
- **Docs**: security policy added (SECURITY.md).

### v2.9.27

- **Update wizard resized (#144).** The wizard no longer fills the screen: about 800x600 on desktop with the release notes scrolling inside, and the page behind is now clearly blurred instead of just dimmed.

### v2.9.26

- **Bigger update wizard (#142).** The in-app update wizard now opens near-viewport on desktop, with the release notes rendered as a formatted, scrollable list (bold section headers, bullets) that grows to fill the dialog and the actions pinned to the bottom. Mobile keeps the bottom sheet.

### v2.9.25

- **Frontend dependency refresh (#140)**: routine stack review (React 19.3, Vite 8.3.2, @vitejs/plugin-react 6.1.1, autoprefixer 10.6.1, postcss 8.5.28). Minor versions only, no code or functionality changes; build and test suite stay green with zero known vulnerabilities.

### v2.9.24

- **Import an existing pool from the web UI (#138)**: the *Pools* view now has an actionable "Import existing pool" action that lists the importable pools (`zpool import`), lets you pick one and requires typing its name to confirm. The Dashboard "known pool is not imported" banner also gets an *Import* button per missing pool, so a pool that fails to auto-import (for example after a power loss) can be brought back from the UI without a shell. Admin only; errors from `zpool import` are surfaced to the user.
- **Warn when a known pool is no longer imported (#136)**: pools the collector has seen before are remembered, and if one disappears from `zpool list` for more than `EASYZFS_POOL_MISSING_AFTER` (default 300 s) a critical `pool_missing` alert is raised and a persistent banner appears on the Dashboard. A fresh install never alerts for a pool it has never seen, and repeated detections are de-duplicated. Read-only: EasyZFS never imports a pool on its own.

### v2.9.23

- **Telegram alert channel (#134)**: alerts can now reach a Telegram chat through the Bot API (`sendMessage`), configured with a bot token and a chat id. It uses the same alert pipeline as the other channels (per-event, ES/EN templates, severity prefix).
- **Alert channels are now configurable from the UI (#134)**: Telegram, ntfy, Gotify, syslog, SMTP email and the outgoing webhook can be configured from *Settings → Alert channels*, with per-channel status, an inline form and a test button, and changes apply without restarting the service. Configuration is stored in the database; the previous environment variables (`TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`, `NTFY_URL`, `GOTIFY_URL`, `SYSLOG_HOST`, `SMTP_*`, `WEBHOOK_SECRET`) only seed the first run. Secrets (bot token, ntfy topic, SMTP password) are write-only and are never returned by the API.
- **Hardened ntfy/Gotify/Telegram delivery**: network errors no longer leak the topic or the bot token in logs, only transient failures (429/5xx/transport) are retried (4xx are permanent), and long messages are truncated on rune boundaries.
- **New endpoints**: `GET /api/channels`, `PUT`/`DELETE /api/channels/{name}` and `POST /api/channels/{name}/test` (admin). The webhook has no test button because its delivery is asynchronous (queue with retries and a dead-letter table).

### v2.9.22

- **New theme system with four visual skins (#130)**: the interface now ships four distinct looks, switchable from *Settings → Appearance* while keeping the classic one intact for existing users.
  - **Classic** - the familiar light/dark/system look (the default for existing users).
  - **Modern** - the default for new installs (dark or light following your OS): violet accent, borderless cards with soft elevation, pill-shaped active nav and a subtle radial halo.
  - **Phosphor** - a CRT/terminal aesthetic: JetBrains Mono everywhere, zero radius, scanlines and a grid background, HUD-cornered cards, segmented meters and squared uppercase buttons/badges, with a phosphor-green identity.
  - **Brutalist** - cream paper with 2px black borders, hard offset shadows, signal-yellow primary buttons, marker-underlined titles and black active nav with yellow text.
- **Theme and mode are now separate**: pick a family (*Classic / Modern / Phosphor / Brutalist*) and, for Classic and Modern, a mode (*System / Light / Dark*). Each family offers its own accent palette (its default accent preselected) and the accent picker works on every theme while state colors stay semantic. Density and reduced-motion are preserved under every skin.
- **Slightly larger type** in the Dashboard and the disk-health sections, and the rebuild banner now uses a blue (info) accent in the Modern theme.

### v2.9.21

- **Throttle ZFS collector when no UI is connected (#126)**: the web UI keeps an SSE stream open to `/api/events`, so the `ZpoolCollector` now uses the hub's subscriber count as a presence signal. While the UI is open it runs a full collection every `EASYZFS_ZPOOL_INTERVAL` (default 10 s). When the UI is closed it falls back to a cheap health/alert heartbeat every `EASYZFS_ZPOOL_ALERT_INTERVAL` (default 60 s) and only runs a full collection every `EASYZFS_ZPOOL_IDLE_INTERVAL` (default 300 s). Background alerts (DEGRADED, scrub, capacity) keep firing at least every minute, and capacity series still persist every 10 minutes, while idle nodes issue dramatically fewer `zpool`/`zfs` commands.

### v2.9.20

- **Reduce sudo/journald log volume from periodic collectors (#124)**: the EasyZFS service generated tens of thousands of sudo log entries per day because every `zpool`/`zfs` command run by the collectors was logged by `sudo` as an allowed command. Add `Defaults:easyzfs !pam_session, !log_allowed` to the sudoers file so allowed commands are no longer logged; failed attempts still are. Complement this with TTL caches in `ZpoolCollector` for stable pool properties (`autotrim`, `checkpoint`, `compressratio`) and for `zpool status -t`, plus a new `EASYZFS_ZPOOL_INTERVAL` environment variable (default 60 s) to control the collector tick interval. Validated on real Proxmox nodes: `journalctl -g 'easyzfs :'` drops from thousands of entries per day to near zero while pool status, datasets and snapshots keep updating.

### v2.9.19
- **Installer fix: unbound variable error resolved**: the installer script no longer fails with an "existing_webhook: unbound variable" error during configuration. The WEBHOOK_SECRET is now correctly read from the env file.

- **Live update wizard with streaming progress (#115)**: applying an update now opens a wizard instead of a bare polling row. It starts with a confirmation step (current version, release notes when the release provides them, any failed readiness checks and an explicit downtime acknowledgment), then shows the real stages as they happen (download, install, restart) with a progress bar fed live over a server-pushed stream (`GET /api/update/stream`), and finally waits for the service to come back and reloads the app. Progress is pushed by the server rather than polled, and the readiness checks from `GET /api/update/plan` still block the Apply button when something fails.
- **Availability check is cached on the server (no GitHub rate-limit)**: `GET /api/update/status` now returns a cached result instead of hitting GitHub on every request. The updater checks once at startup and every 24 hours, and the manual "Check for updates" button forces a fresh check via `POST /api/update/check`. This keeps the unauthenticated GitHub API limit (60 requests/hour per IP) from being exhausted on a shared IP. The update ribbon in the interface also reads that server status, so the browser no longer queries GitHub. Optionally, a `GITHUB_TOKEN` in the environment raises the limit further.

### v2.9.18

- **Identify a physical disk by blinking its bay activity LED (#81)**: an "Identify" action runs a short read-only I/O burst against the disk (`dd` to /dev/null, about 8-9 seconds), which makes the bay activity LED blink so the physical slot holding a device is obvious before pulling it out, for example right before a replace. It works on hardware without software-controllable locate LEDs (no SES/SGPIO enclosure), requires no confirmation and is safe for pool members too (it is a direct read). Available on every disk row, in the SMART detail modal and in the replace dialog next to the disk being replaced. The restricted sudoers allowlist gained a single-purpose `dd` rule.
- **Drop the "historical CRC" recommendation; keep the CRC history only in the SMART info bubble (#110)**: the recommendation engine no longer emits the `crc_history` info recommendation (a stable lifetime UDMA CRC counter carries no actionable signal; the actionable growth case is already covered by `check_cable`). The historical CRC count is still visible inside each disk's SMART info bubble, and the info bubble got a visual polish (orientation, title and dot, arrow).

### v2.9.17

- **Pool creation lets you choose the alignment (ashift) (#105)**: `POST /api/pools` accepts an optional `ashift` (9-16; 0 or omitted = auto) and passes `-o ashift=N` to `zpool create`. The create-pool wizard exposes it as a select (Auto, 12 for 4K drives, 13 for 8K NVMe, 9 for 512B sectors). Alignment is immutable after the pool is created, so choosing it at creation time avoids pools silently inheriting a misdetected sector size.
- **Dataset creation lets you choose access-time tracking (#106)**: `POST /api/datasets` accepts an optional `atime` (`on`/`off`/`relatime`) and passes `-o atime=` when set. The new-dataset form defaults to `relatime` (the OpenZFS recommendation), minimizing writes while staying compatible.
- **Pools and vdevs are created with stable `/dev/disk/by-id` paths (#107)**: pool create and vdev add resolve each disk to its stable `/dev/disk/by-id/<id>` path when one exists (base name as fallback), matching the replace flow (#65) and avoiding pools that depend on unstable `sdX` letters between reboots. The disk-to-pool cross-check and temperature join now also match by ByID, which also fixes the same gap for by-id replaces.
### v2.9.16

- **In-app update detects missing systemd restart units (#66)**: `GET /api/update/status` now reports `restartConfigured`, and `GET /api/update/plan` includes a `restart_ready` readiness check. If the host was deployed before the auto-update systemd units existed, the UI disables the Update button and shows a clear message instead of silently downloading the new binary and stalling.
### v2.9.15

- **Toast feedback on every remaining mutating action (#97)**: pool checkpoint/export/scrub/vdev actions, dataset create/edit/rename/encrypt/rewrite, task create/edit/run/cancel, replication jobs, user create/delete, password changes, backups, API keys, disk SMART tests and power-off, and settings saves all now surface a success or error toast. Toggles only show errors; the control itself is the success feedback.
- **Accept the full snapshot path in delete and rollback confirms (#99)**: the confirmation modals display the full `dataset@snapshot` path, so copying that path into the confirm field now enables the button instead of leaving it disabled. The short name (after the `@`) keeps working too.
- **Clearer error and cache refresh when a snapshot no longer exists (#100)**: if an external process (for example, an automatic snapshot prune) removes a snapshot between the UI cache update and the delete/rollback click, ZFS returns a cryptic English "could not find any snapshots to destroy" message. The UI now shows "El snapshot no existe; refresca la lista" and refreshes the snapshot cache immediately after any snapshot mutation, including failed deletes, so stale entries disappear right away.

### v2.9.14

- **Toast notifications for action feedback (#94)**: mutating actions now confirm themselves with a small toast bottom-right, above any open modal. Snapshot and dataset create/delete and rollback show a success toast, and failures surface as an error toast even if you already moved to another view. Auto-dismiss after a few seconds (errors stay longer), manual close, screen-reader announcements and reduce-motion support. No new dependencies. Ported from the community fork coruhoorhan/easyzfs-truenas (AGPL-3.0), thanks coruhoorhan.
- **Fix: destructive actions could not pass the confirm gate (#95)**: deleting a snapshot, rolling back and deleting a task from the UI always failed against a real backend with 400 confirm_required, because the UI sent the short name (or the job id) while the backend requires the full snapshot path (or the job target). The demo mock accepted the short values, which hid the bug. The UI now sends the value the backend expects.

### v2.9.13

- **Long-term capacity trends (#85)**: new Trends view in the navigation with a source picker (pool used %, disk temperature), range buttons from 7 days to 5 years and a dependency-free SVG area chart. Raw samples are rolled up into daily aggregates (avg/min/max per source and day) before they age out of retention, so long ranges stay fast without keeping all the detail.
- **ntfy, Gotify and syslog alert channels (#86)**: besides Web Push, email and webhook, alerts can now reach ntfy, Gotify and a local syslog sink. Each channel is optional and inert unless configured via environment (`NTFY_URL`, `GOTIFY_URL`, `SYSLOG_HOST`…), following the same pattern as SMTP.
- **Read-only API keys (#87)**: admins can generate revocable API keys for external integrations (monitoring, scripts) from Settings. Keys are shown once at creation and stored hashed; they authenticate with `Authorization: Bearer ez_…` and can only read (GET/HEAD), never mutate. An admin reset endpoint is not needed: any admin can revoke a key at any time.
- **Landing: deep SMART health detection (#88)**: the landing and the comparison table now call out that EasyZFS flags disks from sector-level counters (reallocated, pending, offline-uncorrectable) and CRC error history, not just the drive's own self-assessment.

### v2.9.12

- **Optional TOTP two-factor authentication (#84)**: any account can now enable 2FA from Settings → My profile. Activation shows a QR code and secret key for any authenticator app (Google Authenticator, Aegis, 1Password…); confirming with a valid code generates 10 one-time recovery codes (stored hashed, never in plaintext). When 2FA is active, login becomes two-step: password first, then a 6-digit code (or a recovery code). Admins can reset another user's 2FA from the user management panel, and the login rate limit also applies to the second factor.

### v2.9.11

- **Public demo in English by default (#73)**: the hosted demo now resolves the automatic language to English before the first render, so visitors see the UI in English regardless of their browser language. Explicit language choices and regular installs keep their behaviour.
- **Corrected a demo alert that gave wrong ZFS advice (#74)**: the demo dashboard used to show a mock alert claiming 12% fragmentation is high and suggesting a scrub. 12% free-space fragmentation is healthy, and scrubs verify checksums without rewriting data, so they never reduce fragmentation. The alert is now the critical "Pool tank DEGRADED" message the app really emits, matching the actual state of the demo pool.
- **Landing hero CTA renamed (#75)**: the main button now reads "Install EasyZFS" instead of "Install on your NAS" in both languages, since the app runs on any Linux host.
- **Language icon in Settings (#76)**: the language selector in Settings now carries the lucide languages icon, replacing the generic monitor icon on the mobile trigger and appearing beside the select on desktop.

### v2.9.10

- **Safe disk replacement with stable by-id paths (#65)**: the target disk of a replace is now resolved to its stable `/dev/disk/by-id/` path whenever one exists, since kernel sdX names can shift across boots or bay moves. The replace dialog shows an origin/destination summary with model and serial for both disks plus the stable path that will be used, and warns loudly when the selected origin is an ONLINE and healthy member, because replacing it triggers an unnecessary resilver. Server-side guards (same disk, disk already in a pool, undersized target) now compare the resolved device and also catch mixed base/by-id forms.


### v2.9.9

- **Mobile slide transition between views (#60)**: switching views through the bottom navigation on mobile now slides the content in the direction of travel (forward/back) while the bottom nav stays fixed, via the View Transitions API with a fallback to plain navigation where unsupported. Respects `prefers-reduced-motion` and the in-app reduce-motion toggle.

### v2.9.8

- **Binary theme toggle on mobile (#58)**: on screens below 640px the header theme control is now a single sun/moon button that flips light/dark, replacing the three icon-only buttons (system, light, dark). Wider screens keep the labeled three-option pill.

### v2.9.7

- **PWA orientation (#56, #57)**: the manifest now sets `orientation: any`, so the app rotates freely on tablets.

### v2.9.6

- **Tab title (#53)**: browser tab title and PWA name use a plain hyphen instead of an em dash.

### v2.9.5

- **About card links (#50)**: the four tiles now link to their destination (GitHub, the project website, Ko-fi and the Cloudless Club) instead of being static boxes.

### v2.9.4

- **Pull-to-refresh on mobile (#20)**: pull down from the top of any view to reload the app and pick up a newly deployed build without closing and reopening it.

### v2.9.3

- **Settings page rebuilt (Deltos pattern, #44)**: profile card as a compact horizontal bar (avatar, editable name, email, language, password, notifications), Appearance with theme tiles filling half the card plus accent/animation/density controls, a single-row admin bar (update check, backups, users, demo toggle), and a 3-state theme pill in the topbar (system/light/dark).
- **Settings polish (#49)**: Data & thresholds now show save feedback and highlight modified fields in accent until saved; the update-check widget no longer duplicates its label while idle; the demo toggle reads "Activar modo demo"; and the About card follows the Keynest layout (logo, description, low link tiles, one-line version/license/runtime, action buttons).

### v2.9.2

- **Shell layout**: main content constrained to 1400px, user block moved to the topbar (avatar + name, avatar only on mobile), theme button next to the bell, simplified sidebar footer.

### v2.9.1

- **Updater: live progress**: the in-app update now shows download/install/restart progress in real time.

### v2.9.0

- **Updater: readiness checks, update history and rollback**: the update pipeline validates readiness before applying, keeps an update history, and refuses to install a binary that does not run. Applying an update keeps a copy of the binary it replaces, so you can go back to the previous version from Settings; the copy is used up when you use it.

### v2.8.7

- **Updater: weekly auto-check and confirmation toast**: automatic weekly update check and a toast confirming the deployed version.

### v2.8.6

- **Robust SMART test scheduling (#35)**: the scheduler now handles transient `smartctl -t` failures gracefully by checking the command output before declaring an error (e.g. exit code 4 = test already running, which is benign). Disks without SMART support are also skipped in "all" target jobs as defense in depth.

### v2.8.5

- **Release notes in the update ribbon**: when a new version is available, the ribbon now shows a summary of what changed (~600 chars from the GitHub release body) alongside the version number and action buttons. The backend `GET /api/update/status` response also includes `releaseNotes` and `releaseUrl`.

### v2.8.4

- **Historical sparklines (U2)**: pool cards now show a small capacity chart for the last 7 and 30 days under the meter, and each disk row shows a 24h temperature chart. Backed by a new `GET /api/series` endpoint that reads the `series` table with server-side LTTB downsampling, so long ranges render smoothly without shipping thousands of points to the browser.

### v2.8.3

- **Email alert channel (S5)**: alerts can now be delivered by email alongside Web Push and the outgoing webhook. SMTP is configured via environment variables (`SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASS`, `SMTP_FROM`, `SMTP_ENCRYPTION`, `SMTP_TIMEOUT`, optional `SMTP_TEST_TO`). Users with an email set and the alert type enabled receive a message in their language (ES/EN templates, plain text + HTML). The channel stays inert until SMTP is configured.

### v2.8.2

- **Contextual topology help (U4)**: a help bubble next to the topology selector in Create pool and Add vdev explains the selected layout in plain language (mirror, raidz1, raidz2, stripe, what it tolerates and how usable capacity works). The pool card now also shows the same explanation for its layout.

### v2.8.1

- **Outgoing webhook hardened (issue #18)**: alerts are now delivered through a dedicated worker with a bounded queue (cap 64) instead of spawning a goroutine per alert, so a burst queues instead of fanning out N parallel POSTs. Events whose retries are exhausted land in a new `webhook_events` dead-letter table, the payload carries an `event_id` (the alert id) for receiver-side dedup, and response bodies are capped at 64 KiB. The signing secret, timeout and retry count are read once from env at startup, while the URL stays in settings so changes apply without restart.
- **New replication store lookup**: the replication store now fetches a job by id with a direct query instead of listing and filtering (`O(1)` vs `O(n)`).
- **More tests**: 7 concurrency tests for the hub and 11 tests for auth signatures, tampering, expiry, roles and purge, all run under `go test -race`.
- **CI pipeline**: `go vet`, `go test -race`, staticcheck, TypeScript check and the frontend build now run on every push and PR.

### v2.8.0

- **Replication TOCTOU fix**: an atomic job slot (`TryAcquire`/`Release`) prevents double execution of replication jobs. Before, a concurrent tick or manual `RunNow` during the snapshot window could launch a second `zfs send | zfs recv` pipeline against the same destination.
- **Cancel kills the whole pipeline**: replication cancel now kills the entire process group (`Setpgid` + `Kill(-pgid)`), not just the `bash` leader. Children of the pipeline (`zfs send`, `ssh`) are no longer left behind consuming I/O.
- **Option injection blocked**: pool, dataset, snapshot, device and SSH host regexes now anchor to `^[a-zA-Z0-9]`. Names starting with `-` or `.` are rejected, since they were interpreted as flags of `zpool`/`zfs`/`ssh`. Not exploitable as shell injection, but the whitelist was incorrect.
- **Two new concurrency tests** in the replication package run under `go test -race`.
- External security audit, 7-Aug-2026.

### v2.7.0

- **Security audit release**: HTTP security headers on every response
  (`X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, CSP with
  `default-src 'self'`, HSTS, Referrer-Policy, Permissions-Policy). The CSP
  still allows the passive update check against `api.github.com`.
- Roadmap: new phase P3 (security & robustness audit) in
  `docs/auditoria-2026-08-05-webzfs-zfdash.md`.

### v2.6.0

- **Stack updated**: Go deps to date (`modernc.org/sqlite` v1.56.0, `golang.org/x/crypto` v0.54.0) and frontend toolchain (Vite 8, TypeScript 7, Tailwind 4). No API or behavior changes.

### v2.5.0

- **SMART drill-down**: click a disk row to open its full SMART detail (complete attribute table: id, value, worst, threshold, raw, status; self-test history; error log), for ATA and NVMe. Data comes from the collector cache, never `smartctl` on request.
- **Dataset properties**: full property table per dataset (`zfs get all`) with edit and inherit actions. Strict backend whitelist of editable properties and values (`recordsize`, `atime`, `sync`, `quota`, `mountpoint`, etc.), only safe and useful ones: `dedup`/`encryption` stay out.
- New endpoints: `GET /api/disks/{dev}/smart`, `GET /api/disks/{dev}/smart-log`, `GET /api/datasets/{name}/properties`, `PATCH /api/datasets/{name}/properties`, `POST /api/datasets/{name}/properties/{prop}/inherit`. See [API contract](docs/api-contract.md).

## License

[AGPL-3.0](LICENSE)
