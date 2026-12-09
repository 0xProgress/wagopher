# Copilot Build Playbook

How to use GitHub Copilot to build the whole bot, phase by phase, with prompts you can paste, acceptance tests, and a full web UI spec.

Honest expectations: Copilot is fast at scaffolding but it **invents API calls** and **forgets constraints** across long sessions. This playbook works around that with small phases, a standing instructions file, compile-and-test gates, and fakes for anything that needs a real phone.

**Want the agent to run the whole build without stopping?** Use `docs/AGENT-MASTER-PROMPT.md` instead of pasting phases one at a time. It covers the autonomy rules, the checkpoint/resume protocol, the fake-WhatsApp test backend, and the **WhatsApp-code dashboard login** (which overrides the password login described below). The phase prompts here remain the detailed reference for each phase.

---

## 1. Setup (do once)

1. Create the repo (`botname`), add `LICENSE` (AGPL-3.0) and a `.gitignore` containing `data/`, `*.db`, `*.db-wal`, `*.db-shm`, `config.yaml`, `dist/`, `bin/`.
2. Put the docs in the repo:
   ```
   docs/WhatsApp-Bot-Build-Guide.md
   docs/Planning-Costs-and-Risks.md
   docs/Copilot-Build-Playbook.md      <- this file
   .github/copilot-instructions.md     <- the instructions file (also copy to AGENTS.md)
   ```
3. Use **VS Code + Copilot Chat in Agent mode** (it can edit multiple files, run commands, and read errors). Choose the strongest model available to you.
4. Install: Go (latest stable), `ffmpeg`, `yt-dlp` on your PC for testing, plus `golangci-lint` (optional).
5. Have a **second WhatsApp number** for testing. Don't test on your main number.

## 2. How to work with Copilot (the loop)

For **every phase**:

1. New branch: `git checkout -b phase-N-name`
2. Open a **fresh Copilot chat** (long chats drift). First message: *"Read `.github/copilot-instructions.md` and the docs in `docs/`. Confirm you understand, then wait."*
3. Paste the **phase prompt** from section 5.
4. Let it plan. Ask it to **list files it will create** before writing.
5. After it finishes: run `go build ./... && go vet ./... && go test ./...`. Paste any errors back; don't hand-fix blindly.
6. Run the **acceptance test** for that phase (a real WhatsApp action).
7. Ask Copilot: *"Review your own diff against the Definition of Done in the instructions file. List any violations."*
8. Commit, merge, move on.

**Rules of thumb**

- One phase per chat. Never ask for "the whole bot" at once.
- If it uses a whatsmeow function you don't recognise, ask: *"Show me the `go doc` output for that function."*
- If it says "this should work", make it **run** the thing.
- If output drifts from the docs, say: *"This contradicts docs/… section X. Fix it."*
- Keep a running `docs/DECISIONS.md` (Copilot appends a line whenever it makes a non-obvious choice).

## 3. Using Knightbot-MD as a reference (safely)

Canonical repo: `github.com/mruniquehacker/Knightbot-MD` (many forks exist; use the original). It's Node.js + Baileys and mainly a **group-management** bot, so it only helps with a few of your features (sticker flow, general command structure, maybe antidelete/view-once handling if present). I haven't verified which files implement what, so have Copilot **search** rather than assume.

**How to use it**

1. Clone it *outside* your repo (e.g. `~/ref/Knightbot-MD`) and open it in a separate VS Code window or add it as a read-only folder in a multi-root workspace.
2. Ask Copilot to investigate **behaviour**, e.g.:
   > "In `~/ref/Knightbot-MD`, search for how it handles deleted messages (try `grep` for `antidelete`, `protocolMessage`, `REVOKE`, `messages.update`). Summarise *what events it listens to, what it stores, and what edge cases it handles*. Do not copy code. Then tell me how to do the same in whatsmeow."
3. Have it write a short note to `docs/reference-notes/<feature>.md` (behaviour only, in its own words).
4. Implement from your notes, not from their code.

**Licence note:** the README says MIT, but it also carries an "all rights reserved" copyright line. Don't copy code; re-implementing behaviour avoids the question entirely. (Not legal advice.)

**Better Go references:** whatsmeow's `mdtest/main.go` (examples of nearly every API), and `mautrix-whatsapp` (a production Go bridge: media handling, receipts, reconnects).

### Baileys to whatsmeow concept map

| Baileys (Node) | whatsmeow (Go): verify with `go doc` |
|---|---|
| `makeWASocket`, `useMultiFileAuthState` / `creds.json` | `whatsmeow.NewClient` + `sqlstore` container (session in SQLite) |
| `sock.ev.on('messages.upsert')` | `client.AddEventHandler` receiving `*events.Message` |
| Deleted message: `protocolMessage` type `REVOKE` | `events.Message` whose `Message.ProtocolMessage` has type revoke; target ID in its `Key` |
| Edited message: `protocolMessage` `editedMessage` / `messages.update` | `events.Message` with edit info (`IsEdit` and/or a `MESSAGE_EDIT` protocol message; check version) |
| `viewOnceMessage` / `viewOnceMessageV2` / `viewOnce: true` | Same wrappers in the protobuf; `events.Message` may expose `IsViewOnce`; check version |
| `sock.sendMessage(jid, {...})` | `client.SendMessage(ctx, jid, &waE2E.Message{...})` |
| `downloadMediaMessage(...)` | `client.Download*` / `DownloadToFile(...)` |
| Upload media | `client.Upload(...)` (check for a reader/streaming variant) |
| `sock.profilePictureUrl(jid)` | `client.GetProfilePictureInfo(...)` |
| Pair code | `client.PairPhone(...)` |
| Presence/read receipts | `client.SendPresence`, `client.MarkRead` |
| Reactions | `ReactionMessage` in the incoming message; sending via `BuildReaction` or constructing the message |

---

## 4. Acceptance testing without a phone (design for testability)

You can't unit-test WhatsApp itself, so:

- Wrap whatsmeow in a `Messenger` interface (send text/media, react, download-to-file, upload, get profile picture, own JID).
- Features take a `Messenger` and a `Store`. Tests use a fake `Messenger` that records calls and an in-memory SQLite.
- **Unit tests:** `inScope`, away-schedule (incl. midnight wrap), number normalisation, SSRF checks, currency parsing, janitor expiry, migrations, settings validation.
- **Feature tests with fakes:** feed a synthetic "message arrives" then "revoke arrives" sequence and assert the fake received the forward.
- **Real-phone tests:** a checklist in `docs/TESTING.md` (section 7 below). These are the ones *you* run.

---

## 5. Phase prompts (copy, paste, verify)

> Each prompt assumes Copilot has read the instructions file and docs. Keep each phase on its own branch.

### Phase 0: Repo bootstrap

**Prompt**
> Initialise the Go module `github.com/<you>/botname`. Create the directory layout from the Build Guide. Add `cmd/bot/main.go` that only prints the version (set via `-ldflags -X main.version`), a `Makefile` with targets `build`, `test`, `lint`, `run`, `dist` (cross-compile static binaries for linux/amd64, linux/arm64, windows/amd64 with `CGO_ENABLED=0`), a `config.example.yaml`, a basic GitHub Actions workflow (`go vet`, `go test`, build), and SPDX headers. No features yet.

**Accept:** `make build && ./bin/botname --version` works; CI file present.

---

### Phase 1: Config, logging, connect, pair

**Prompt**
> Implement `internal/config` (YAML file + env var overrides + CLI flags: `--data`, `--host`, `--port`, `--debug`, `--version`), `log/slog` setup (WARN default, DEBUG with `--debug`; whatsmeow loggers at WARN), and `internal/wa` that opens whatsmeow's `sqlstore` (SQLite via modernc, WAL, busy_timeout), creates the client, and connects. If not paired: show a QR in the terminal (use a small Go QR library) **and** support pairing by phone number via `PairPhone` (`--pair-phone 234...`). Handle `Connected`, `Disconnected`, `LoggedOut` with one concise log line each; ignore unknown events silently. Graceful shutdown on SIGINT/SIGTERM. Verify every whatsmeow call with `go doc` first.

**Accept:** scan once, stop, restart: reconnects without re-pairing; console shows only 1 to 3 short lines; Ctrl+C exits cleanly.

---

### Phase 2: Messenger interface, router, command registry

**Prompt**
> Add the `Messenger` interface and a whatsmeow-backed implementation. Build the event router (cache handler slot first, then privacy handlers, then command dispatcher; leave empty hooks for now). Implement the command registry exactly as in the Build Guide (Name, Aliases, Category, Summary, Usage, Examples, Run) with `init()` self-registration, the dispatcher (configurable prefix, owner-only by default, unknown commands ignored, `recover()` around each command), and commands `ping`, `menu`, `help <cmd>`. `menu` and `help` are generated from the registry. Add unit tests for parsing and dispatch using a fake `Messenger`.

**Accept:** `/ping` replies; `/menu` lists categories; `/help ping` shows usage; someone else sending `/ping` gets no reply.

---

### Phase 3: Store, migrations, settings, scope

**Prompt**
> Implement `internal/store` with a `Store` interface and a SQLite implementation, plus embedded versioned migrations (`schema_version`). Create the `settings` table and the settings keys from the Build Guide (all features default OFF, `owner_only` ON, `cache_media` off). Implement validation for each key (enum values, ranges), an in-memory cached copy per account refreshed on write, and `inScope(feature, chatJID, isGroup)` with scopes `off|all|private|groups|chats` (plus per-feature chat lists). Implement the `/settings` command (view; set; show cost hint when enabling `cache_media`). Table-driven tests for validation and `inScope`.

**Accept:** fresh DB has all features off; `/settings antidelete private` persists across restart; invalid values are rejected with a friendly message.

---

### Phase 4: Message cache, media pipeline, janitor

**Prompt**
> Implement `internal/cache`. For every incoming message (cache handler runs first): unwrap, classify kind, skip protocol/reaction/self-forward noise, and **only store if `inScope()` says some feature needs it**. Store the row (schema in the Build Guide). For media, **only if `cache_media` covers this chat and kind**, enqueue a download job: a bounded queue plus a worker pool (default 2) that streams to `data/media/<account>/<msgid>` via `DownloadToFile`, enforcing a per-file size cap and total disk cap (delete oldest first), with a per-job timeout. Never block the event handler; if the queue is full, drop with a DEBUG log. Implement the janitor: every 10 minutes delete expired rows and files; hourly reconcile orphans; wipe `data/tmp` on startup; pause caching if the data volume is above 90% full. Unknown media types are stored as kind `other` with no error output. Add tests for expiry, size caps, orphan cleanup, and queue overflow.

**Accept:** with defaults, nothing is stored; enable `antidelete all` + `cache_media all`, send yourself a photo from the second number: row + file appear; after TTL both disappear; RSS stays flat during a burst of 30 images.

---

### Phase 5: Antidelete and antiedit

**Prompt**
> Implement antidelete and antiedit in `internal/features`. Detect revoke and edit events (verify the exact whatsmeow event shapes with `go doc` and a debug log of a real event). On revoke: respect `inScope`, ignore the owner's own deletes, look up the cached row, and forward to the owner's self-chat with a clear header (who, chat, time) and the content (text, or re-upload cached media from disk by streaming). On edit: send old to new to the self-chat, store the new version in `message_edits`, and update the cached body. If the original isn't cached, log at DEBUG and stay silent. All sends go through a shared rate limiter. Add tests with a fake `Messenger`.

**Accept (real phone):** delete text, image, voice note, sticker, in private and in a group: each forwards correctly when scoped on; nothing forwards when scoped off; edit shows old to new twice in a row.

---

### Phase 6: Antiviewonce

**Prompt**
> Implement antiviewonce. Detect view-once in all wrapper forms (V1, V2, and flag-on-media; verify with `go doc`). Always cache view-once media on arrival when the feature is on for that chat. Modes: `react` (the owner reacts with the configured emoji to a view-once message, then forward from cache to the self-chat) and `auto` (forward immediately). Prevent double-forwarding (a `forwarded` column or bounded set). If the cache has expired, tell the owner in the self-chat instead of failing silently. Tests with fakes for: photo, video, voice, double reaction, expired cache.

**Accept (real phone):** react to a fresh view-once photo 10 times in a row (different messages): all 10 arrive; reacting twice to one message forwards once.

---

### Phase 7: Away message

**Prompt**
> Implement the away message: triggers only for incoming private messages (groups only if `away_groups` is on), ignores self/status/newsletter/bots, one reply per chat per `away_cooldown_h` using the `away_log` table, optional schedule `HH:MM-HH:MM` in the configured timezone including midnight-crossing windows, a small random delay (1 to 3 s) before replying, and commands `/away on|off|set <text>|schedule <window>`. Heavy unit tests for the schedule logic and cooldown.

**Accept:** two messages within an hour from a friend produce one reply; schedule outside its window produces none.

---

### Phase 8: Utilities

**Prompt (send as separate small prompts, one command at a time)**
> Implement the `<command>` command per the Build Guide table. Requirements: honour defaults/caps; all heavy work through bounded workers; friendly short errors; unit tests for the pure parts.

Order: `time` → `qr` → `currency` → `getpp` → `sticker` + `toimg` (ffmpeg, queued, 1 at a time) → `calc` → `remind` (persisted, survives restart) → `save` → `status` (auto-view toggle) → `ghost` → `dl`.

`getpp` details to include in its prompt: no argument = current chat's picture; with a number, normalise (`+234…`, `0807…`, `234…`; configurable default country code), build the user JID, fetch the picture, send it in the **current** chat; if the contact hides it or has none, reply with one clear line.

`dl` details to include in its prompt: validate URL scheme; SSRF-safe dialer (resolve once, dial that IP, block private/loopback/link-local incl. IPv6, re-check on redirect); direct-file route (HEAD + stream with size cap); everything else via `yt-dlp` (argument list, `--` before the URL, timeout, `--max-filesize`); send as video/audio/image/document by MIME; optional `audio` flag; concurrency limit 1 to 2; temp files cleaned with `defer`. If `yt-dlp` is missing, direct links only, with a clear message.

**Accept:** each command works once with good input and once with bad input, with no console noise.

---

### Phase 9: Web API

**Prompt**
> Implement `internal/web` API (details in section 6): **WhatsApp-code login** exactly as specified in `docs/AGENT-MASTER-PROMPT.md` (number, then 8-digit single-use code sent over WhatsApp; setup token for first run; console `login-code` recovery; generic responses to prevent number enumeration; attempt and request rate limits), server-side hashed sessions in an `HttpOnly`+`SameSite=Strict` cookie, CSRF token on all mutating routes, SSE endpoints for pairing and live events, JSON endpoints for accounts, settings, commands (from the registry), stats, and logs (a bounded in-memory ring buffer of feature events, no message content). Add handler tests with `httptest`.

**Accept:** in fake-WhatsApp mode: request a code for the owner number, read the code from the fake's sent-messages, verify it, get a session, change a setting (bot behaviour changes without restart); a wrong code 5 times invalidates it; a non-authorised number gets the identical generic response and no message; a write without the CSRF token is rejected.

---

### Phase 10: Web UI

See the full spec in section 6. **Prompt**
> Build the dashboard UI exactly per the "Web UI spec" in `docs/Copilot-Build-Playbook.md` section 6: Alpine.js (vendored), hand-written CSS with design tokens, light/dark, mobile-first, no CDN, embedded via `embed.FS`. Implement pages in this order: Login, Setup wizard, Overview, Privacy, Utility, Commands, Logs, Account. Every view has loading, empty, and error states. Settings autosave with optimistic UI and rollback. Produce screenshots after each page (using Playwright if available) and check them against the spec.

**Accept:** a first-time user can go from "fresh install" to "antidelete working" using only the browser, in under 3 minutes.

---

### Phase 11: Doctor, tool detection, packaging, docs

**Prompt**
> Implement `botname doctor` (version, OS/arch, data dir writable, free disk, DB opens, `ffmpeg`/`yt-dlp` found and runnable from `./bin` then `PATH`, dashboard port available) and startup tool detection that disables `/sticker`, `/toimg`, or `/dl` with a clear message when tools are missing (reflected in `/menu` and the dashboard). Add Dockerfile (multi-stage, includes ffmpeg + yt-dlp), the Pterodactyl install script and egg variables from the Build Guide, GitHub Actions release workflow (build 3 binaries + checksums on tag), README (what it is, 60-second quick start, screenshots, ban-risk and privacy disclaimers), CONTRIBUTING.md (how to add a command), SECURITY.md, issue templates.

**Accept:** fresh clone to running bot with one command; the install script works on a clean Linux container for both architectures; `doctor` output is accurate.

---

### Phase 12: Hardening

**Prompt**
> Review the whole repo against the Pre-release checklist in `docs/Planning-Costs-and-Risks.md`. List every unchecked item and fix them. Add `net/http/pprof` on a localhost-only debug port behind `--debug`. Run `govulncheck` and `golangci-lint`; fix findings. Write `docs/PERFORMANCE.md` with measured idle and peak RSS from a 24h soak.

**Accept:** soak test passes: flat memory, bounded disk, quiet console, no goroutine growth.

---

## 6. Web UI spec

**Goal:** a dashboard that feels like a polished product: fast, calm, obvious. People should be able to flip switches *and understand what each one does*.

### 6.1 Tech and constraints

- **Alpine.js** (vendored) + plain ES modules + one hand-written CSS file with design tokens. No build step, no framework toolchain, no CDN, works fully offline.
- Served by Go from `embed.FS`; every API call is same-origin.
- **Mobile-first** (many people will open it from a phone on a panel host), then tablet/desktop.
- **Light and dark** via `prefers-color-scheme` plus a manual toggle (stored in `localStorage` in try/catch).
- **Accessible:** semantic HTML, labelled controls, visible focus rings, keyboard navigable, AA contrast, `prefers-reduced-motion` respected.
- Fast: under 150 KB total JS+CSS (excluding fonts); system font stack by default.

### 6.2 Design tokens

```
Spacing scale: 4, 8, 12, 16, 24, 32
Radius: 10px cards, 8px inputs, 999px pills
Type: system-ui; 14/16/20/28; weights 400/600
Colors (tokens, not literals): --bg, --surface, --surface-2, --text, --text-muted,
  --border, --accent, --accent-contrast, --success, --warning, --danger
Accent: one calm colour (e.g. teal/green family); danger red only for destructive actions
Elevation: 1px border + very subtle shadow; no heavy gradients
```

### 6.3 Layout

- **Desktop:** left sidebar (Overview, Privacy, Utility, Commands, Logs, Account) + content column (max width about 860px).
- **Mobile:** bottom tab bar (5 icons) + top bar with status pill.
- **Top bar everywhere:** bot name, connection status pill (Connected / Connecting / Needs pairing / Logged out), theme toggle.
- Toasts for saves/errors (bottom, auto-dismiss, `aria-live`).

### 6.4 Pages

**1. Login (WhatsApp code)**
- Step 1: phone number field ("We'll send a code to your WhatsApp"). Step 2: 8-digit code field (numeric keypad on mobile, `autocomplete="one-time-code"`), a Resend button with a cooldown timer, a "Use a different number" link.
- Same generic confirmation whether or not the number is authorised. Clear errors for wrong/expired code; lockout message with a countdown.
- A small "Locked out? Run `login-code` in the bot console" help link.

**2. Setup wizard (first run, and whenever the account is logged out)**
- Reached only via the one-time **setup token** URL printed in the console (WhatsApp isn't linked yet, so no login code can be sent). Without a valid token, the page shows "Open the setup link from the bot console."
- Step 1: *Welcome / risk note.* Plain-language WhatsApp ban-risk notice and a "I understand" checkbox.
- Step 2: *Link WhatsApp.* Live QR (SSE, auto-refreshing), or "Link with phone number" (enter number, show the 8-char code). Success state with a checkmark.
- Step 3: *Pick what to turn on.* Four cards (Antidelete, Antiedit, Antiviewonce, Away) each with a one-line explanation and a switch; **all off by default**; a "Skip, I'll do this later" link.
- Finish: summary + link to Overview.

**3. Overview**
- Status card: connection, account number (masked partially), uptime, version.
- "What's on" card: list of enabled features with their scope.
- Health card: cache size on disk, free disk, RAM (RSS), queue depth, cache-miss rate.
- If nothing is enabled: friendly empty state with a button to Privacy.
- If tools are missing (`ffmpeg`/`yt-dlp`): warning banner with what's disabled.

**4. Privacy**
- One card per feature (Antidelete, Antiedit, Antiviewonce, Away).
- Each card: switch, **scope selector** (Off / All chats / Private only / Groups only / Specific chats), a "How it works" expandable (2 to 4 plain sentences), and a **cost note** where relevant ("Saves media on this device for 48h, up to 500 MB").
- *Specific chats* opens a searchable chat picker with chips.
- Global section: media caching (`cache_media`), retention hours, size caps, "Wipe cache now" (confirmation dialog, shows size to be deleted).
- Antiviewonce: mode (React / Auto) + emoji picker (a small fixed set).
- Away: text area (character counter), cooldown, schedule (two time pickers + timezone), groups toggle, "Preview message".

**5. Utility**
- General: command prefix, timezone, default country code, owner-only toggle.
- Tools status table (ffmpeg, yt-dlp): found/missing, version, path.
- Downloader limits: max size, timeout, concurrency.
- Currency: default base currency.

**6. Commands (docs)**
- Search box; grouped by category; each command is a card with summary, usage, examples, aliases, and a "requires" badge (e.g. needs ffmpeg).
- Generated from `/api/commands` (the registry), never hand-maintained.

**7. Logs**
- Live feed (SSE) of **feature events only** (e.g. "Antidelete forwarded 1 message (private)"), never message content.
- Filters: feature, level; pause/resume; "Download debug bundle" (version + doctor output + last 200 log lines).

**8. Account**
- Connection details, "Reconnect", "Log out of WhatsApp" (confirmation), "Re-pair".
- Authorised numbers (your linked number is always authorised; add or remove others), active sessions with "sign out everywhere".
- About: version, licence (AGPL-3.0), link to repo, ban-risk and data-storage notes.

### 6.5 Interaction rules

- Settings **autosave** (debounced). Optimistic UI; on failure, revert the control and show a toast with the reason.
- Every list/page has **loading skeletons**, an **empty state**, and an **error state with Retry**.
- Destructive actions use a confirmation dialog that names exactly what will happen.
- Unsaved/invalid inputs show inline validation messages, not alerts.
- Live updates (status pill, health, logs) use SSE with automatic reconnect; show "Reconnecting…" if the stream drops.
- Copy is short, friendly, and honest. No jargon without a one-line explanation.

### 6.6 API contract (JSON; all under `/api`, cookie session + `X-CSRF-Token` on writes)

| Method and path | Purpose | Notes |
|---|---|---|
| `POST /auth/request-code` | Ask for a login code | Always the same generic response; sends over WhatsApp only if authorised; rate-limited |
| `POST /auth/verify` | Submit number + code | Max 5 attempts per code; sets session cookie; returns CSRF token |
| `POST /auth/setup` | Redeem the console setup token | Only while the account is unlinked; returns a short-lived setup session |
| `POST /logout` | Sign out | |
| `GET /status` | Connection, account, uptime, version, tool status | Poll or use SSE |
| `GET /events` (SSE) | Live status + feature events | Reconnect-safe |
| `POST /pair/qr` and `GET /pair/stream` (SSE) | Start QR pairing / stream codes | Emits `code`, `success`, `timeout` |
| `POST /pair/phone` | Pair by phone number | Returns the pairing code |
| `GET /settings` | All settings + validation metadata | Includes allowed values and cost hints |
| `PUT /settings/{key}` | Change one setting | Validated server-side; returns new value |
| `GET /chats` | Searchable chat list for scope picker | Names only, no messages |
| `GET /commands` | Registry dump | For the docs page |
| `GET /stats` | RSS, disk use, queue depth, cache-miss rate | |
| `POST /cache/wipe` | Wipe cache | Returns bytes freed |
| `GET /logs` | Recent feature events (ring buffer) | Filterable |
| `GET /debug-bundle` | Download diagnostic text | Excludes secrets and message content |
| `POST /account/logout`, `POST /account/reconnect` | Account actions | |
| `GET/PUT /auth/numbers` | List / edit extra authorised numbers | The linked number can't be removed |
| `GET/DELETE /auth/sessions` | List / revoke sessions | "Sign out everywhere" |

Error shape: `{ "error": { "code": "invalid_value", "message": "…" } }`.

### 6.7 UI quality checklist

- [ ] Works at 360px width with no horizontal scroll
- [ ] Dark and light themes both look right
- [ ] Every control reachable by keyboard; focus visible
- [ ] No request leaves the origin (check the network tab)
- [ ] First-run flow completed from a fresh install using only the browser (except for copying the setup link from the console)
- [ ] Login with a WhatsApp code works; wrong, expired, and reused codes are rejected; lockout and cooldown messages are clear
- [ ] Every setting has a one-line explanation; costs are stated plainly
- [ ] Empty/loading/error states exist on every page
- [ ] Total JS+CSS under the budget

---

## 7. `docs/TESTING.md` template (you run these on a real phone)

Use your second number as the sender. Tick before each release.

| Test | Private | Group |
|---|---|---|
| Delete text | ☐ | ☐ |
| Delete image | ☐ | ☐ |
| Delete video | ☐ | ☐ |
| Delete voice note | ☐ | ☐ |
| Delete sticker | ☐ | ☐ |
| Edit text (twice) | ☐ | ☐ |
| View-once photo (react) | ☐ | ☐ |
| View-once video (react) | ☐ | ☐ |
| View-once (auto mode) | ☐ | ☐ |
| Delete while feature scoped *off* (expect nothing) | ☐ | ☐ |
| Delete after bot restart (message cached before restart) | ☐ | ☐ |
| Delete of a message that arrived while bot was off (expect silent) | ☐ | ☐ |
| Away: first message replies, second within cooldown doesn't | ☐ | n/a |
| `/getpp` (no arg), `/getpp <number>`, hidden-picture contact | ☐ | ☐ |
| `/sticker` image, short video; `/toimg` | ☐ | ☐ |
| `/dl` YouTube, TikTok, direct mp4, bad URL, private-IP URL (must refuse) | ☐ | ☐ |
| `/qr`, `/time`, `/currency`, `/calc`, `/remind` (survives restart) | ☐ | ☐ |
| Console stays quiet throughout | ☐ | ☐ |

---

## 8. Common Copilot failure modes and fixes

| Symptom | Fix |
|---|---|
| Uses a whatsmeow method that doesn't exist | "Run `go doc` for it; if it doesn't exist, find the right API." |
| Loads media into `[]byte` | Point to rule 2; ask for `DownloadToFile` and a bounded worker |
| Puts heavy work in the event handler | Point to rule 3; ask for enqueue + worker |
| Adds a big dependency for a tiny job | "Use the standard library; justify any new dependency." |
| Writes `TODO` or stubs | Point to rule 10; ask it to finish or state what's blocked |
| Prints stack traces/noisy logs | Point to rule 4; ask for one-line logs and DEBUG for detail |
| Forgets defaults-off or `inScope` | Quote rules 5 and 6 back at it |
| Rewrites unrelated files | "Only touch files needed for this phase; show the diff plan first." |
| Long chat starts drifting | Open a new chat, re-read the instructions file |

---

## 9. Suggested pace

| Phase | Sessions |
|---|---|
| 0 to 3 | 1 to 2 days |
| 4 to 7 (the privacy core) | 3 to 4 days, mostly real-phone testing |
| 8 utilities | 2 to 3 days |
| 9 to 10 web | 3 to 4 days |
| 11 to 12 | 2 to 3 days |

**First milestone:** after Phase 6 you can retire Cypher X. Everything after is polish and extras.
