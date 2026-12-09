# Planning: Resources, Costs, Reliability and Risks

Companion to `WhatsApp-Bot-Build-Guide.md`. Read this *before* Phase 4, because most of these decisions are cheap now and expensive to change later.

> Numbers marked **(estimate)** are planning figures, not measurements. Phase 0 below tells you how to measure the real ones early.

---

## 1. Where every resource goes

| Resource | What consumes it | Biggest risk | Control |
|---|---|---|---|
| **RAM** | whatsmeow client(s), in-flight media, SQLite page cache, settings maps | Media loaded as `[]byte`; many concurrent downloads | Stream to disk, semaphore, `GOMEMLIMIT` |
| **Disk** | Media cache, SQLite DB, temp files from `/dl`, logs | Cache growing forever; temp files not cleaned | TTL, total disk cap, janitor, `defer` cleanup, log rotation |
| **CPU** | ffmpeg (stickers), yt-dlp, JSON/proto parsing | Several ffmpeg/yt-dlp at once on a 1 vCPU box | Job queue, concurrency of 1–2, timeouts |
| **Bandwidth** | Media download on arrival, forwarding to self-chat, `/dl` | Auto-caching every media message in busy groups | Cache media only when a feature needs it, size cap, mute noisy chats |
| **Network connections** | One WebSocket per account | Reconnect storms | Rely on whatsmeow's built-in reconnect, don't add your own loop |
| **Your time** | Upstream API changes, yt-dlp breaking, WhatsApp protocol changes | Silent breakage after months of neglect | Update policy (section 7), health checks, CI |
| **Money** | VPS, bandwidth overage, domain | Mostly none for self-hosting; real only if hosted | Section 9 |

---

## 2. Cost map per feature

Know what each toggle costs, so the dashboard can show it ("this setting stores media on your disk").

| Feature | RAM | Disk | CPU | Bandwidth | Notes |
|---|---|---|---|---|---|
| Message cache (text only) | tiny | tiny (rows) | tiny | none | Safe default |
| Antidelete (text) | tiny | tiny | tiny | none | |
| Antidelete (media) | spike during download (streamed = small) | **large**, bounded by cap | low | **every incoming media file** | The expensive one |
| Antiedit | tiny | tiny | tiny | none | Text only |
| Antiviewonce (react mode) | same as media caching, but only for view-once | small | low | only view-once media | Cheap: view-once media is rare |
| Antiviewonce (auto) | same | small | low | same | Same cost as react mode, since both cache on arrival |
| Away message | tiny | tiny (one row per chat) | tiny | one text message per reply | |
| Sticker / toimg | spike (image/video in memory) | temp | **ffmpeg, moderate** | one upload | Queue it |
| `/dl` | spike if buffered | **temp, large** | **yt-dlp, high** | **large** | Hardest to bound; strict caps |
| getpp / qr / time / currency | tiny | none | tiny | tiny | |

**Design decision:** make media caching *granular* in settings:

- `cache_media: off | viewonce_only | private | groups | all`
- **Defaults to `off`** (as does every feature). Users opt in knowingly, and the dashboard shows the cost next to the switch.
- Each privacy feature also has its own scope (`off | all | private | groups | chats`), evaluated by one shared `inScope()` function, so the cache never stores anything for a chat where no feature is active.

This single setting controls most of your disk and bandwidth cost.

---

## 3. Memory plan

1. **Stream, never buffer.** Use `DownloadToFile` for incoming media. For uploads, check whether your whatsmeow version offers a reader-based upload (`UploadReader`) so a forwarded file isn't read fully into memory; if only the `[]byte` version is available, enforce the size cap *before* reading.
2. **Download semaphore:** a buffered channel of size 2–3 per process. Excess jobs wait in a bounded queue; if the queue is full, drop with a DEBUG log (never block the event handler).
3. **Never do heavy work inside the event handler.** The handler should only decide and enqueue. Workers do the downloading, ffmpeg, and uploading.
4. **Size caps everywhere:** media cache cap (default 25 MB per file), `/dl` cap (50 MB), sticker input cap (10 MB).
5. **SQLite memory:** set `cache_size` to a small value (e.g. a few MB), `journal_mode=WAL`, `synchronous=NORMAL`.
6. **Go runtime:** run with `GOMEMLIMIT` and, in Docker/Pterodactyl, a container memory limit above it. Rule of thumb: set `GOMEMLIMIT` to about 80% of the panel limit (e.g. `400MiB` on a 512 MB server) to leave room for ffmpeg/yt-dlp subprocesses, which are **not** counted by `GOMEMLIMIT`. If the panel limit is 256 MB or less, disable `/sticker` video and `/dl` by default.
7. **Subprocess memory counts too:** ffmpeg and yt-dlp are separate processes outside `GOMEMLIMIT`. Run them with `ulimit`/cgroup limits, or at least timeouts, and one at a time.
8. **No unbounded maps:** anything keyed by chat or message (the "already forwarded" set, away cooldowns in memory) needs a max size or TTL eviction. Prefer the DB for anything that grows.

**Target (estimate):** one connected account, idle: roughly 20–50 MB RSS. Peaks during media jobs should stay under about 150 MB with the semaphore and caps in place. Measure this in Phase 0.

---

## 4. Disk and data lifecycle

**Retention rules**

- Message rows: default **48h** TTL, configurable (24h to 7d).
- Media files: same TTL as their row, **plus** a total cap (default 500 MB per account); when exceeded, delete oldest first.
- Edit history rows: same TTL as the parent message.
- Away log, reminders: keep; they're tiny. Prune fired reminders after 7 days.
- Temp dir for `/dl` and ffmpeg: a dedicated `data/tmp/`, wiped on startup and cleaned with `defer` after each job.
- Logs: rotate (e.g. 10 MB x 3 files) if you write to a file.

**Janitor (single goroutine)**

1. Every 10 minutes: delete expired rows, then their files.
2. Every hour: reconcile. Remove files on disk with no DB row (orphans), and rows whose file vanished.
3. On startup: wipe `tmp/`, run one reconcile.
4. Watch free disk space: if the data volume is above 90% full, pause media caching and warn in the dashboard and in your self-chat.

**SQLite settings (set once, centrally)**

```
journal_mode = WAL
synchronous  = NORMAL
busy_timeout = 5000
foreign_keys = ON
```

- Allow **one writer**: use a small connection pool (`SetMaxOpenConns` low), or serialize writes through a single goroutine.
- Run `PRAGMA wal_checkpoint(TRUNCATE)` periodically so the WAL file doesn't grow.
- Run `VACUUM` rarely (monthly, offline) or use `auto_vacuum=INCREMENTAL`.

**Privacy of stored data**

- Message cache contains other people's messages. Keep it short-lived, file permissions `0600`, directory `0700`.
- Offer a "wipe cache now" button and command.
- If hosted: encrypt media at rest (per-account key) and document it.

---

## 5. Reliability plan

**Failure modes and what happens**

| Failure | Expected behaviour | Planning response |
|---|---|---|
| Bot offline for a while | Messages arriving then are not cached; deletes of those can't be recovered | Run under a supervisor (systemd/Docker `restart: unless-stopped`); tell the user plainly in the docs |
| WhatsApp disconnects you | whatsmeow reconnects automatically | Log one line on disconnect and one on reconnect; no retry loop of your own |
| `LoggedOut` event (unlinked from phone) | Session is dead | Mark account "needs re-pair", notify in dashboard; do not retry |
| Process crash / panic | Bot restarts | `recover()` around every command and handler; supervisor restarts; panic count in metrics |
| Disk full | Writes fail | Disk watermark pauses caching before it happens |
| DB corruption/lost | Lose the cache; **losing the whatsmeow session store means re-pairing** | Back up the session DB (see below) |
| Download hangs | Worker stuck | Per-job `context.WithTimeout` for every network and subprocess call |
| yt-dlp outdated | `/dl` stops working for a site | Auto-update on a schedule (Docker rebuild or `yt-dlp -U`), friendly error message |
| Currency API down | `/currency` fails | Serve last cached rate with a "rates from X hours ago" note |
| Event handler blocks | Backlog, memory growth | Handlers enqueue only; workers are bounded |

**Backups**

- The **session store** (whatsmeow's device tables) is the one irreplaceable file. Losing it means re-scanning the QR. A daily copy using SQLite's online backup (`VACUUM INTO` or the backup API) is enough.
- The message cache is disposable. **Do not** back it up.
- Settings are small and important. Include them in the same backup.

**Graceful shutdown order:** stop accepting events, let workers finish (with a deadline), `client.Disconnect()`, checkpoint and close the DB.

---

## 6. WhatsApp-specific risk plan

WhatsApp does not authorize unofficial clients. You can't remove this risk; you can avoid triggering it.

**Behaviours that raise the chance of a restriction**

- Sending many messages quickly, especially to people who haven't messaged you.
- Identical messages to many chats.
- Using an outdated client version.
- Connecting from a datacenter IP while the phone is elsewhere (more relevant when hosted).

**Your plan**

1. **Send-rate limiter** in one place (e.g. max N sends per minute per account, plus a small random delay before replies).
2. **No broadcast/bulk features.** Your scope already avoids this, so keep it that way.
3. **Away message:** one reply per chat per cooldown, never to groups by default.
4. **Self-chat forwards** (antidelete/viewonce) are low volume; still go through the same limiter.
5. **Keep whatsmeow current.** It tracks WhatsApp's protocol version; an old pinned version can be refused or flagged. Check for updates at least monthly.
6. **Don't hide the risk:** put a plain disclaimer in the README and the dashboard's pairing screen.
7. **Use a secondary number to test**, not your main one, until the bot has proven stable.

**LID addressing:** WhatsApp is moving contacts to LID identifiers. Plan a small helper `resolveSender(info)` used everywhere so a future change touches one function, not twenty.

---

## 7. Maintenance and change plan

- **Pin versions** (`go.mod`), and upgrade whatsmeow **deliberately**: read its changelog/commits, run your manual test matrix, then merge. Don't auto-upgrade.
- **Migrations from day 1:** embed versioned SQL migrations (e.g. with `goose` or a simple `schema_version` table). Adding a column later without a migration system is how self-hosters get broken installs.
- **Settings are forward-compatible:** unknown keys ignored, missing keys use defaults. Never require users to re-enter settings after an update.
- **Release versioning:** semantic versions, a `CHANGELOG.md`, and a `/version` command.
- **CI:** `go vet`, tests, lint, and a build on every push. Add a scheduled weekly CI run so you notice dependency breakage even when you're not coding.
- **Deprecation policy:** if you rename a command, keep the old name as an alias for a release.

---

## 8. Security plan

| Area | Risk | Plan |
|---|---|---|
| Commands | Anyone messaging you triggers commands | `owner_only=on` by default; allowlist optional |
| Subprocesses | Command injection via URLs/filenames | Use `exec.Command` with an argument list, **never** a shell string; `--` before URLs; validate input |
| `/dl` | SSRF to internal addresses | Block private/loopback/link-local ranges, re-check after redirects, DNS-rebinding aware (resolve once, dial that IP) |
| Files | Path traversal | Generate filenames yourself (IDs/UUIDs), never from user input |
| Dashboard | Unauthorized access | Bind `127.0.0.1` on a PC; on a panel it must listen publicly, so login is a **WhatsApp one-time code** (8 digits, 5 min, single-use, hashed, attempt/request/IP rate limits, generic responses so numbers can't be enumerated). Before linking, a console-printed **setup token** gates the wizard. Recovery via console `login-code`. Hashed server-side sessions, secure cookies, CSRF, warn about plain HTTP |
| Login codes sent over WhatsApp | Counts toward your send rate; fails if the account is disconnected or banned | Share the send rate limiter; console `login-code` recovery path; never auto-retry code sends in a loop |
| Secrets | Passwords/tokens in logs or repo | Env vars or config file outside the repo, `.gitignore` `data/` and config, never log message bodies at INFO |
| Dependencies | Supply-chain issues | Pin, run `govulncheck` in CI, keep deps few |
| Self-chat forwards | Leaking content if you share the instance | Forward only to the account owner's JID, never configurable via chat input |
| Open-source repo | Accidentally committing a session DB | `.gitignore` for `*.db`, `data/`; add a pre-commit check |

---

## 9. Hosting and money

**Self-hosting a personal bot (your main use):** the bot is light enough for the smallest VPS tier or a home machine. The real costs are the machine you already have, plus occasional bandwidth if you use `/dl` heavily.

**Planning figures for hosted multi-user (estimate, validate with measurements):**

| Factor | Rough planning assumption | How to verify |
|---|---|---|
| Idle RAM per connected account | tens of MB | Connect 5, then 20 test accounts, read RSS |
| Disk per account | bounded by the per-account cap (e.g. 500 MB) x number of accounts | Multiply the cap, don't hope |
| Bandwidth per account | dominated by media caching and `/dl` | Count bytes in/out in metrics |
| CPU | spikes from ffmpeg/yt-dlp | Queue and limit globally, not only per account |

**Guardrails so hosting can't surprise you:**

- Per-account quotas (cache size, daily `/dl` count, sticker jobs).
- **Global** job queue limits, so 50 users running `/dl` at once can't take the server down.
- Hard cap on number of accounts per instance until you've measured.
- Hosted users get the same defaults as everyone: `cache_media: off`.
- Bandwidth: check your VPS provider's included traffic and set an alert before the limit.

**Cost decision rule:** stay self-host-first. Only invest in hosted features (user accounts, quotas, Postgres, billing, abuse handling, privacy policy) once the self-hosted version is stable and people are asking for it.

---

## 10. Observability (so problems are visible, not hidden)

A clean console should mean *nothing is wrong*, not *nothing is reported*.

- **Console:** WARN and above, plus one-line lifecycle events (connected, disconnected, feature fired).
- **File log (rotating) at DEBUG** when `debug: true`, for bug reports.
- **`/healthz` endpoint:** account connected states, DB reachable, disk free, last event time.
- **Counters** (exposed on the dashboard, optionally Prometheus format): messages cached, forwards sent, forwards failed, cache misses on delete ("not found in cache"), panics recovered, queue depth, RSS.
- **Cache-miss rate is your key quality metric.** If antidelete misses often, you'll see it before users complain.
- **Self-chat alerts** for important states only: needs re-pair, disk low. Rate-limit them.

---

## 11. Decisions to lock before coding

| Decision | Recommended default | Why |
|---|---|---|
| SQLite driver | `modernc.org/sqlite` (pure Go) | No CGO, easy cross-compile and Docker |
| DB layout | Single DB file for session + app data | Simpler backups and setup |
| Default retention | 48h | Covers "I saw a delete later that day" |
| Feature defaults | **All off**, individually scoped | Zero cost and zero surprise on first run |
| Media caching default | `off` | You choose scope and cost knowingly |
| Command trigger | Owner only | Safe default |
| Concurrency | 2 download workers, 1 ffmpeg, 1 yt-dlp | Predictable CPU/RAM |
| License | **AGPL-3.0** | Prevents closed-source resale; fixed before the first public commit |
| Deployment path | PC (dev) then Pterodactyl panel, VPS maybe later | Build static binaries and path-relative data from day one |
| Dashboard | Embedded in the bot binary, single-instance | One process, one port, works on a panel |
| Hosted multi-user mode | Postponed | Avoids legal/ops burden early |
| Project name | pick one | Needed for repo, module path, Docker image |

**Answered:**

1. Media antidelete scope: fully configurable per feature and per chat scope, with **defaults off**.
2. Where it runs: PC during development, then a Pterodactyl panel host, then maybe a VPS.
3. Dashboard: baked into the bot, for that one instance (not a multi-user portal).
4. Licence: AGPL-3.0.

---

## 12. Phase 0: measure before you build features

Do this right after Phase 1 (connected skeleton), in an evening:

1. **Baseline:** run the connected idle bot for 24h and note RSS, CPU, and disk growth (`ps`, `/proc`, or `go tool pprof`).
2. **Media test:** receive 50 images and 5 videos (send from a second number); record the peak RSS with streaming downloads.
3. **Soak test:** leave it running 48–72h with caching on; confirm memory is flat and the janitor keeps disk bounded.
4. **Flood test:** send 100 messages in 1 minute into a group; confirm the queue stays bounded and the console stays quiet.
5. **Record the numbers** in `docs/PERFORMANCE.md` so contributors can spot regressions.

Add `net/http/pprof` on a localhost-only debug port; it makes memory questions answerable in minutes.

---

## 13. Pre-release checklist

- [ ] Idle RSS and peak RSS measured and recorded
- [ ] Disk stays bounded after 72h soak
- [ ] Janitor tested: expired rows, orphan files, missing files
- [ ] Every subprocess has a timeout and a size/duration cap
- [ ] No shell string execution anywhere
- [ ] SSRF tests pass (localhost, `10.x`, `169.254.169.254`, redirects, DNS rebinding)
- [ ] Panics in a command don't kill the bot
- [ ] Restart keeps session (no re-pair) and settings
- [ ] Session DB backup tested by restoring it
- [ ] Migrations tested from the first schema version to the latest
- [ ] Dashboard bound to localhost by default; login rate-limited
- [ ] README states the ban risk and the data it stores
- [ ] `.gitignore` covers `data/`, `*.db`, config with secrets
- [ ] CI green; `govulncheck` clean
- [ ] Manual delete/edit/view-once matrix passed (text, image, video, voice, sticker; private and group)
- [ ] First run with defaults: nothing cached, nothing forwarded, nothing auto-replied
- [ ] Each scope (`all`, `private`, `groups`, `chats`) verified for every privacy feature
- [ ] Binaries built for linux/amd64, linux/arm64, and Windows; each starts on a clean machine
- [ ] Panel test: install script on a fresh Pterodactyl server, bot starts, dashboard reachable on the allocated port
- [ ] Missing `ffmpeg` / `yt-dlp` tested: bot still starts, affected commands disabled with a clear message
- [ ] `botname doctor` output is accurate in the panel container
- [ ] Panel memory limit tested with `GOMEMLIMIT` set; no OOM kills during the flood test

---

## 14. Pterodactyl deployment plan

**Why it needs its own plan:** a panel gives you a small, locked-down container, so assumptions that hold on your PC break there.

| Constraint | Consequence | Plan |
|---|---|---|
| Hard memory limit | OOM kill if exceeded, with no warning | `GOMEMLIMIT` about 80% of the limit; semaphore on media jobs; test at the limit |
| Only `/home/container` persists | Anything outside is lost on restart | All paths relative to `--data`; no writes elsewhere |
| No root, no package manager | Can't `apt install ffmpeg` | Ship static `ffmpeg`/`yt-dlp` into `./bin` via the install script |
| One allocated port | Dashboard must use it | `--port {{SERVER_PORT}}`, `--host 0.0.0.0` |
| Plain HTTP in front | Password sent unencrypted | Mandatory password, README warning, optional tunnel/proxy guide |
| Restarts from the panel (SIGTERM, then kill) | Abrupt stop risks DB damage | Handle SIGTERM, graceful shutdown within a few seconds, SQLite WAL |
| Shared disk quota | Cache could fill it | Disk cap and watermark check against the data volume |
| Image may be Alpine/musl | glibc-only tools fail | Static bot binary; `doctor` checks tools; degrade gracefully |
| Possible shared datacenter IP | Slightly higher WhatsApp scrutiny | Use a secondary number first, rate-limit sends (section 6) |

**Egg checklist**

- [ ] Install script detects architecture and downloads the right binary
- [ ] Optional tool downloads can't fail the install
- [ ] Startup command uses `{{SERVER_PORT}}`
- [ ] Variables: `SETUP_TOKEN` (optional), `AUTO_UPDATE_TOOLS`, `GOMEMLIMIT`, `LOG_LEVEL`
- [ ] Panel console accepts `login-code` and `setup-token` (stdin) for lockout recovery
- [ ] "Server ready" detection string in the egg matches a line the bot prints once on start
- [ ] Stop command is a signal (SIGTERM), not a console text command
