# Building Your Own WhatsApp Bot in Go (whatsmeow)

A step-by-step guide to replacing a bloated closed-source bot with a small, open-source, clean one. It covers what to build, how it fits together, and the order to build it in.

> **API note:** whatsmeow changes often. Function signatures (especially `context.Context` parameters) shift between versions. Treat the snippets here as the *shape* of the code and check the godoc for the version you install: https://pkg.go.dev/go.mau.fi/whatsmeow

---

## 0. Goals and principles

| Goal | What it means in practice |
|---|---|
| Lightweight | One Go binary, no Node.js, a few tens of MB of RAM |
| Clean console | WARN-level logs, every unknown event handled, zero error spam |
| Reliable privacy features | Cache messages **at receive time**, not at delete time |
| Small surface | About 20 commands, no plugin system, a compiled-in registry |
| Open source | Easy to read, easy to self-host, easy for others to fix |
| Dashboard | Flip switches and read docs in a browser |

**Design rules to keep yourself honest**

1. One source of truth for commands (the registry feeds `/menu`, `/help`, and the dashboard docs).
2. One source of truth for settings (the DB feeds both the bot and the dashboard).
3. Every event type has a handler, even if the handler is a silent no-op.
4. No feature ships without a "done when" test (each phase below has one).

---

## 0.5 Decisions locked in

| Topic | Decision |
|---|---|
| **Feature defaults** | **Everything is OFF on first run.** Nothing is cached, forwarded, or auto-replied until you turn it on. The dashboard shows a "nothing enabled yet" banner. |
| **Feature scope** | Every privacy feature is individually scoped (see the settings table): off, all chats, private only, groups only, or specific chats. |
| **Safety defaults** | `owner_only` stays **on** (only you can run commands). That's access control, not a feature. |
| **Where it runs** | 1) your PC during development, 2) a Pterodactyl panel host, 3) maybe a VPS later. Design for all three from day one. |
| **Dashboard** | Baked into the bot binary (`embed.FS`), one process, one port. Scope: the single bot instance, not a multi-user portal. **Login: enter your number, receive a one-time code on WhatsApp.** |
| **Licence** | **AGPL-3.0** (decide before the first public commit; relicensing later needs every contributor's consent). |
| **Binary** | Static Go binary (`CGO_ENABLED=0`), built for linux/amd64 and linux/arm64, plus a Windows/macOS build for your PC. |
| **Database** | SQLite via `modernc.org/sqlite` (pure Go). Postgres only if/when you host for many users. |

---

## 1. Feature list

### Tier 1: Core (build these first)

| Feature | Why it's worth it |
|---|---|
| **Menu / help** | `/menu` lists categories, `/help <cmd>` shows usage. Generated from the registry. |
| **Antidelete** | Forward the original of any deleted message (text or media) to your self-chat. |
| **Antiedit** | Show the old version when someone edits a message. |
| **Antiviewonce** | React to a view-once message to forward it to your self-chat. Optional auto mode. |
| **Away message** | Auto-reply once per chat per cooldown, with an optional schedule. |
| **Settings** | `/settings` in chat plus the dashboard toggles. |

### Tier 2: Utility (your list)

| Feature | Notes |
|---|---|
| **sticker / toimg** | Image or short video to sticker, and back. Needs `ffmpeg`. |
| **getpp** | No args gives the current chat's picture. With a number, that contact's picture. |
| **qr** | Text or URL to QR image. |
| **time** | Time in any city or timezone. |
| **currency** | `/currency 100 usd ngn`, with rates cached about 1h. |
| **dl** | One command that auto-routes any URL (see Phase 9). |

### Tier 3: Recommended extras (small, high value for a personal bot)

| Feature | Why |
|---|---|
| **Status saver** (`/save` as a reply to a status) | Pairs naturally with your privacy tools. |
| **Auto-view status** (toggle) | Cheap to build, commonly wanted. |
| **Remind** (`/remind 30m call mum`) | Small, useful, easy with a persisted table. |
| **Calc** | Tiny and handy. |
| **Ghost mode** (don't send read receipts) | Fits the privacy theme. |
| **Ping / uptime** | Doubles as a health check. |
| **Allowlist / owner-only mode** | Prevents anyone else from running commands on your account. |

### Skip (deliberately)

Group moderation, economy games, 400 image-effect plugins, AI wrappers, a plugin loader. Each one adds code you'll have to maintain. If you ever want one, add it as a normal command in the registry.

**Final command set (about 20):**
`menu, help, ping, settings, antidelete, antiedit, antiviewonce, away, sticker, toimg, getpp, qr, time, currency, dl, save, remind, calc, status, ghost`

---

## 2. Architecture

```
                 +-----------------------------+
 WhatsApp  <---> |  whatsmeow Client (per acct) |
                 +--------------+--------------+
                                | events
                      +---------v---------+
                      |   Event Router     |
                      +--+------+-------+--+
                         |      |       |
            +------------v+  +--v----+  +v-------------+
            | Message cache|  |Privacy|  | Command      |
            | (always runs)|  |handlers| | dispatcher   |
            +------+-------+  +--+----+  +------+-------+
                   |             |              |
                   +------+------+--------------+
                          v
                   +-------------+        +-------------+
                   |   Store     | <----> | Web API/UI  |
                   | (SQLite/PG) |        | (embedded)  |
                   +-------------+        +-------------+
```

**Key idea:** the cache handler runs for *every* incoming message before anything else. Antidelete, antiedit, and antiviewonce are all just "look something up in the cache when a trigger event arrives."

### Project layout

```
botname/
├── cmd/bot/main.go
├── internal/
│   ├── wa/            # client manager, event router
│   ├── cache/         # message + media caching, janitor
│   ├── features/      # antidelete, antiedit, antiviewonce, away
│   ├── cmds/          # one file per command + registry.go
│   ├── store/         # Store interface
│   │   ├── sqlite/
│   │   └── postgres/  # later
│   ├── web/           # REST API + SSE + embedded UI
│   │   └── ui/        # static frontend
│   └── config/
├── data/              # runtime: db files, media cache (gitignored)
├── config.example.yaml
├── Dockerfile
├── LICENSE
└── README.md
```

---

## 3. Phase 1: Skeleton, pair, connect

**Goal:** the bot logs in, stays connected, and prints almost nothing.

```bash
mkdir botname && cd botname
go mod init github.com/<you>/botname
go get go.mau.fi/whatsmeow@latest
go get modernc.org/sqlite        # pure-Go SQLite, no CGO needed
```

Minimal `main.go` (shape only):

```go
package main

import (
    "context"
    "fmt"
    "os"
    "os/signal"
    "syscall"

    _ "modernc.org/sqlite"
    "go.mau.fi/whatsmeow"
    "go.mau.fi/whatsmeow/store/sqlstore"
    "go.mau.fi/whatsmeow/types/events"
    waLog "go.mau.fi/whatsmeow/util/log"
)

func main() {
    ctx := context.Background()
    dbLog := waLog.Stdout("DB", "WARN", true)
    container, err := sqlstore.New(ctx, "sqlite", "file:data/wa.db?_pragma=foreign_keys(1)", dbLog)
    if err != nil { panic(err) }

    device, err := container.GetFirstDevice(ctx)
    if err != nil { panic(err) }

    client := whatsmeow.NewClient(device, waLog.Stdout("Client", "WARN", true))
    client.AddEventHandler(func(evt any) {
        switch v := evt.(type) {
        case *events.Message:
            _ = v // router goes here in Phase 2
        case *events.Connected, *events.LoggedOut:
            // log at INFO yourself, once
        default:
            // IMPORTANT: unknown events are silently ignored
        }
    })

    if client.Store.ID == nil {
        qrChan, _ := client.GetQRChannel(ctx) // must be called BEFORE Connect
        if err := client.Connect(); err != nil { panic(err) }
        for item := range qrChan {
            if item.Event == "code" {
                fmt.Println("Scan this QR string:", item.Code) // render with a QR lib
            }
        }
    } else {
        if err := client.Connect(); err != nil { panic(err) }
    }

    c := make(chan os.Signal, 1)
    signal.Notify(c, os.Interrupt, syscall.SIGTERM)
    <-c
    client.Disconnect()
}
```

**Also add:** pairing by phone number (the "enter code on your phone" flow) via `client.PairPhone(...)` for people who can't scan a QR.

**Clean console tips**
- Use `"WARN"` for whatsmeow loggers, and add a `debug: true` config flag for `"DEBUG"`.
- Add your own tiny logger (`slog`) and log only meaningful things: connected, disconnected, feature fired.
- Add a `default:` branch in every type switch.

**Done when:** you scan once, restart the binary, and it reconnects without asking again, with a quiet console.

---

## 4. Phase 2: Command registry and router

**Goal:** typing `/ping` works, and adding a command means adding one file.

```go
// internal/cmds/registry.go
type Command struct {
    Name     string
    Aliases  []string
    Category string // "Privacy", "Utility", "General"
    Summary  string
    Usage    string
    Run      func(ctx *Ctx, args []string) error
}

var registry = map[string]*Command{}

func Register(c *Command) {
    registry[c.Name] = c
    for _, a := range c.Aliases { registry[a] = c }
}
```

Each command file self-registers:

```go
func init() {
    Register(&Command{
        Name: "ping", Category: "General",
        Summary: "Check the bot is alive", Usage: "/ping",
        Run: func(c *Ctx, _ []string) error { return c.Reply("pong") },
    })
}
```

`Ctx` wraps the client, the event, the account settings, and helper methods (`Reply`, `React`, `SendToSelf`, `Download`).

**Dispatcher rules**
- Prefix is configurable (default `/`).
- By default, only **your own messages** trigger commands (`evt.Info.IsFromMe`). Add an optional allowlist later.
- Unknown command: ignore silently (don't spam chats).
- Wrap each command in `recover()` so one panic never kills the bot.

**Build `/menu` and `/help` now.** They iterate the registry, grouped by `Category`. Because they're generated, they stay correct forever.

**Done when:** `/ping`, `/menu`, and `/help ping` work.

---

## 5. Phase 3: Store and settings

**Goal:** a persistent place for settings and (next phase) the message cache.

```go
// internal/store/store.go
type Store interface {
    GetSetting(ctx context.Context, acct, key string) (string, bool, error)
    SetSetting(ctx context.Context, acct, key, val string) error
    AllSettings(ctx context.Context, acct string) (map[string]string, error)
    // message cache + away log added in later phases
}
```

**Settings table**

```sql
CREATE TABLE settings (
  account_id TEXT NOT NULL,
  key        TEXT NOT NULL,
  value      TEXT NOT NULL,
  PRIMARY KEY (account_id, key)
);
```

**Settings keys (defaults)**

| Key | Default | Meaning |
|---|---|---|
| `prefix` | `/` | Command prefix |
| `antidelete` | `off` | Scope: `off`, `all`, `private`, `groups`, or `chats` (only chats on its list) |
| `antiedit` | `off` | Same scopes as antidelete |
| `antiviewonce` | `off` | Mode: `off`, `react`, or `auto`; plus the same scopes |
| `cache_media` | `off` | `off`, `viewonce_only`, `private`, `groups`, `all`. Controls how much disk and bandwidth the bot uses. Antidelete for media only works for chats covered by this setting. |
| `<feature>_chats` | empty | Chat list used when scope is `chats` (add/remove with `/antidelete add` in a chat, or in the dashboard) |
| `vo_react_emoji` | `👀` | Emoji that triggers viewonce forward |
| `away` | `off` | on/off |
| `away_text` | `I'm away right now…` | Message body |
| `away_cooldown_h` | `6` | Hours between replies per chat |
| `away_schedule` | `` | e.g. `22:00-07:00` (empty = always when on) |
| `away_groups` | `off` | Reply in groups? |
| `timezone` | `Africa/Lagos` | For schedules and `/time` |
| `owner_only` | `on` | Only you can run commands |

Keep an in-memory copy per account and refresh it whenever a setting changes (the dashboard calls the same `SetSetting`).

**Scope helper (write once, use everywhere):** one function `inScope(feature, chatJID, isGroup) bool` reads the setting and answers "should this feature act on this chat?". The cache, antidelete, antiedit, antiviewonce, and away handlers all call it, so scoping behaves identically everywhere and adding a new scope later touches one place.

**Settings changes are validated:** unknown values are rejected with a clear message, and enabling `cache_media` shows a one-line cost note in the dashboard ("stores media on disk for 48h, up to N MB").

**Done when:** `/settings` shows current values and `/settings antidelete all` changes one.

---

## 6. Phase 4: Message cache (the most important phase)

**Goal:** every message that might be needed later is saved *the moment it arrives*.

**Why:** when someone deletes a message or media, WhatsApp removes it from its servers. If you only try to fetch it after the delete event, it's gone. That's most likely why your old bot works "sometimes."

```sql
CREATE TABLE messages (
  account_id  TEXT NOT NULL,
  chat_jid    TEXT NOT NULL,
  msg_id      TEXT NOT NULL,
  sender_jid  TEXT NOT NULL,
  from_me     INTEGER NOT NULL,
  ts          INTEGER NOT NULL,
  kind        TEXT NOT NULL,      -- text, image, video, audio, doc, sticker, ...
  body        TEXT,               -- text or caption
  media_path  TEXT,               -- file on disk, if cached
  media_mime  TEXT,
  view_once   INTEGER NOT NULL DEFAULT 0,
  expires_at  INTEGER NOT NULL,
  PRIMARY KEY (account_id, chat_jid, msg_id)
);
CREATE INDEX idx_messages_expires ON messages(expires_at);

CREATE TABLE message_edits (
  account_id TEXT, chat_jid TEXT, msg_id TEXT,
  version INTEGER, body TEXT, ts INTEGER,
  PRIMARY KEY (account_id, chat_jid, msg_id, version)
);
```

**Cache handler logic (runs first, for every `*events.Message`)**

1. Unwrap the message (`evt.UnwrapRaw()` or the already-unwrapped `evt.Message`, depending on version).
2. Skip protocol messages (revokes and edits are *triggers*, not content), reactions, and your own outgoing messages (unless you want them).
3. Classify the kind and extract text/caption.
4. If it's media **and** a relevant feature is on (antidelete for media, or view-once capture), download it now **straight to disk** with `client.DownloadToFile(...)` (not `Download`, which loads the whole file into RAM) and save to `data/media/<acct>/<msgid>`. See `Planning-Costs-and-Risks.md` for the full resource plan.
5. Insert the row with `expires_at = now + retention` (default 48h, configurable).

**Guardrails**
- **Media size cap** (e.g. 25 MB) so a 500 MB video can't fill your disk.
- **Janitor goroutine**: every 10 minutes, delete rows past `expires_at` and their files.
- **Only cache what's needed**: with the defaults (everything `off`) the cache stores nothing. Text is cached only for chats where `inScope()` says antidelete/antiedit is active; media only if `cache_media` also covers that chat and kind.
- Handle download errors quietly (log at DEBUG), including the "unsupported media" type that was spamming your old console. Unknown kinds go to the `default:` branch and are stored as `kind="other"`.

**Done when:** you send yourself a photo from another account, and a row plus file appear in the cache; after the TTL, both disappear.

---

## 7. Phase 5: Antidelete and antiedit

**Deletes** arrive as a `Message` whose `ProtocolMessage.Type == REVOKE`; the target ID is in `ProtocolMessage.Key.ID`. **Edits** arrive as a protocol message of type `MESSAGE_EDIT` (newer whatsmeow versions also expose `evt.IsEdit`) carrying the new content.

**Antidelete flow**
1. Detect revoke, get `(chat, targetID)`.
2. Check the setting (`all` / `private` / `groups`) and ignore deletes of your own messages.
3. Look up the cached row.
4. If found, send to your self-chat:
   ```
   🗑️ Deleted message
   From: <name/number>   Chat: <chat>   Sent: <time>
   <body or media>
   ```
   Media is re-uploaded from `media_path` (`client.Upload` then `SendMessage`).
5. If not found, log at DEBUG and move on (no console error).

**Antiedit flow**
1. Detect edit, get target ID and new text.
2. Look up the cached original (or the latest stored version).
3. Send to your self-chat: `✏️ Edited: <old> → <new>`.
4. Insert the new text into `message_edits` and update `body` so a second edit compares against the latest.

**Your self-chat JID:** `client.Store.ID.ToNonAD()`

**Things to verify with real tests**
- Delete a text, an image, a voice note, and a sticker.
- Delete in a group and in a private chat.
- Delete a message that arrived while the bot was offline (expected: not cached, no error).

**Done when:** all four delete types forward correctly and an edit shows old to new.

---

## 8. Phase 6: Antiviewonce

**Modes**
- `react` (default): when *you* react with your trigger emoji to a view-once message, forward it to your self-chat.
- `auto`: forward every view-once message automatically.

**Flow**
1. In the cache handler, detect view-once. Depending on version it's `evt.IsViewOnce` or a `ViewOnceMessage` / `ViewOnceMessageV2` wrapper or a `ViewOnce` flag on the image/video message. **Always cache the media at arrival** and mark `view_once=1`.
2. For `auto`: forward right after caching.
3. For `react`: on a `ReactionMessage` from you, look up `ReactionMessage.Key.ID` in the cache. If the row is `view_once=1` and the emoji matches `vo_react_emoji`, forward it.
4. Don't re-send the same one twice (keep a small "already forwarded" set, or add a `forwarded` column).

**Edge cases to test**
- Photo, video, and voice note view-once.
- React twice (should forward once).
- React after the TTL expired (reply "no longer cached" to your self-chat instead of failing silently).

**Done when:** reacting to a fresh view-once photo reliably lands it in your self-chat, ten times in a row.

---

## 9. Phase 7: Away message

**Rules**
- Trigger on incoming **private** messages (groups only if `away_groups=on`).
- Ignore your own messages, bots, status broadcasts, and newsletters.
- Reply at most once per chat per `away_cooldown_h`. Track this in a table:
  ```sql
  CREATE TABLE away_log (
    account_id TEXT, chat_jid TEXT, last_reply INTEGER,
    PRIMARY KEY (account_id, chat_jid)
  );
  ```
- If `away_schedule` is set (`22:00-07:00`), only reply inside that window, evaluated in the `timezone` setting. Handle windows that cross midnight.
- Add a short randomized delay (1–3s) before replying so it looks natural.

**Commands:** `/away on`, `/away off`, `/away set <text>`, `/away schedule 22:00-07:00`.

**Done when:** a friend messages twice in an hour and gets one reply; after the cooldown, they get another.

---

## 10. Phase 8: Utility commands

| Command | Implementation notes |
|---|---|
| `/sticker` | Reply to an image or short video. Image: resize to 512×512 WebP. Video: `ffmpeg` to animated WebP, max about 6s. Send as `StickerMessage`. |
| `/toimg` | Reply to a sticker; convert WebP to PNG (or first frame for animated). |
| `/getpp [number]` | No arg: current chat JID. With number: normalize to digits, build JID `<digits>@s.whatsapp.net`, call `GetProfilePictureInfo`, download the URL, send as an image. If the user hides it, reply "Profile picture is private or not set." |
| `/qr <text>` | Go QR library, PNG out, send as image. |
| `/time <city or tz>` | Map common names to IANA zones (`Lagos` to `Africa/Lagos`), or accept IANA directly. Use `time.LoadLocation`. Default to your own tz. |
| `/currency 100 usd ngn` | Free rates API, cache for about 1h in memory, handle API failure with a clear message. Never hardcode rates. |
| `/save` | Reply to a status; download and send it to your self-chat. |
| `/remind 30m text` | Store in a `reminders` table; a goroutine ticks every 30s and fires due ones (survives restarts). |
| `/calc <expr>` | Use an expression-evaluator library; never `eval`. |

**Number handling for `getpp`:** accept `+234…`, `0807…`, or `234…`. Strip non-digits, apply a configurable default country code for numbers starting with `0`.

**Done when:** each command works once with the happy path and once with bad input (clear error message, no console errors).

---

## 11. Phase 9: The `/dl` command (universal downloader)

**Flow**
1. Validate the URL (scheme must be `http` or `https`).
2. **SSRF protection (mandatory if anyone else uses your instance):** resolve the host and reject loopback, private (`10/8`, `172.16/12`, `192.168/16`), link-local (`169.254/16`, which includes cloud metadata), and IPv6 equivalents. Re-check after redirects.
3. Route by type:
   - Direct file link (HEAD says `video/*`, `audio/*`, `image/*`, or a known extension): download directly with a size cap.
   - Everything else: shell out to **`yt-dlp`** (it covers YouTube, TikTok, Instagram, Twitter/X, Facebook, and hundreds of others).
4. Enforce: max size (e.g. 50 MB), max duration, a timeout (e.g. 90s), and a per-account concurrency limit of 1–2.
5. Send as video, audio, image, or document depending on the MIME type. Use the document type for anything over WhatsApp's media limits.
6. Optional flags: `/dl <url> audio` to extract audio only.
7. Clean up temp files in a `defer`.

**Done when:** a YouTube link, a TikTok link, a direct `.mp4`, and a bad URL all behave sensibly.

---

## 12. Phase 10: Web dashboard

**Stack:** Go `net/http` + `embed.FS` for static files + a small vanilla JS (or Alpine/Preact) frontend. No build toolchain needed for self-hosters.

**API**

```
POST /api/login                 -> session cookie (admin password from config)
GET  /api/accounts              -> list + status
POST /api/accounts              -> start pairing
GET  /api/accounts/{id}/pair    -> SSE stream of QR codes / pair status
GET  /api/accounts/{id}/settings
PUT  /api/accounts/{id}/settings/{key}
GET  /api/commands              -> registry dump (docs page)
GET  /api/accounts/{id}/logs    -> recent feature events
```

**Pages**
1. **Login**
2. **Accounts:** pair via QR (live-updating over SSE) or pair code; status (connected/disconnected); logout
3. **Privacy:** toggles and dropdowns for antidelete/antiedit/antiviewonce/away with a one-line "how this works" under each
4. **Utility:** timezone, default country code, prefix, owner-only
5. **Commands (docs):** auto-generated from the registry, with usage and examples
6. **Logs:** the last N feature events ("antidelete forwarded 1 message")

**Security basics (even for self-hosting)**
- **Bind address is configurable.** Default `127.0.0.1` on your PC. On a Pterodactyl panel the egg sets it to `0.0.0.0` and the port to the panel-allocated one (`{{SERVER_PORT}}`).
- **Login is a WhatsApp one-time code, not a static password.** The owner enters a phone number; if it's authorised, the bot sends an 8-digit single-use code (5-minute expiry, rate-limited) to that WhatsApp. Before WhatsApp is linked, a one-time **setup token** printed to the console gates the setup wizard, and a console `login-code` command is the lockout recovery. Full spec: `docs/AGENT-MASTER-PROMPT.md`.
- Panels usually give plain HTTP. Warn in the README that the password travels unencrypted unless the host puts HTTPS/a proxy in front, and consider offering a Cloudflare Tunnel or reverse proxy guide.
- Store only hashes: login codes (in memory), session tokens, and the setup token. Compare in constant time. Never log codes or tokens.
- Set `HttpOnly`, `SameSite=Strict` cookies and add CSRF protection on state-changing routes.
- Rate-limit login.

**Done when:** you toggle antidelete in the browser and the bot's behaviour changes with no restart.

---

## 13. Phase 11: Packaging and open source

- **Config** (`config.yaml` or env vars): data dir, web bind address, admin password, retention hours, media size cap, log level.
- **Dockerfile:** multi-stage build; final image includes `ffmpeg` and `yt-dlp`.
  ```
  docker run -d -v ./data:/data -p 127.0.0.1:8080:8080 botname
  ```
- **README:** what it is, one-command install, screenshots of the dashboard, privacy/ban-risk disclaimer.
- **LICENSE:** **AGPL-3.0.** Anyone can use, modify, and host the bot, but anyone running a modified version as a service must publish their changes. This stops closed-source resale of your work, which is the exact problem you're escaping with Cypher X. Add the licence file and an SPDX header (`// SPDX-License-Identifier: AGPL-3.0-only`) before the first public commit. (Not legal advice; if you ever want a different licence later, you'll need agreement from every contributor.)

### Building the release binaries

```bash
# static, no CGO, works on any Linux of the same architecture (glibc, musl, Debian, Alpine)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o dist/botname-linux-amd64 ./cmd/bot
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o dist/botname-linux-arm64 ./cmd/bot
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o dist/botname-windows-amd64.exe ./cmd/bot
```

Automate this with a GitHub Actions workflow that runs on tag push and uploads the binaries (and a `checksums.txt`) to a GitHub Release. The install script below downloads from that release.

### Pterodactyl panel deployment

A Pterodactyl "egg" has three parts: a **Docker image**, an **install script** (runs once as root in a separate container and writes to `/mnt/server`, which becomes `/home/container`), and a **startup command** (runs on every start as a non-root user with no package manager).

**Compatibility:** a static Go binary only fails if the CPU architecture is wrong. The install script detects it, so the same egg works on amd64 and arm64 hosts.

**Install script**

```bash
#!/bin/bash
set -e
cd /mnt/server
mkdir -p data bin

ARCH=$(uname -m)
case "$ARCH" in
  x86_64)  BOT=botname-linux-amd64; YT=yt-dlp_linux ;;
  aarch64) BOT=botname-linux-arm64; YT=yt-dlp_linux_aarch64 ;;
  *) echo "Unsupported architecture: $ARCH"; exit 1 ;;
esac

curl -fL -o botname "https://github.com/<you>/botname/releases/latest/download/$BOT"
chmod +x botname

# optional helper tools: failure here must NOT break the install
curl -fL -o bin/yt-dlp "https://github.com/yt-dlp/yt-dlp/releases/latest/download/$YT" && chmod +x bin/yt-dlp || echo "yt-dlp skipped"
# ffmpeg: download a static build for your arch and copy the ffmpeg binary into bin/ (|| true so it can't fail the install)
```

> Check the exact release asset names when you write the script. They change over time.

**Startup command**

```
./botname --data ./data --host 0.0.0.0 --port {{SERVER_PORT}}
```

**Egg variables (suggested)**

| Variable | Purpose |
|---|---|
| `SETUP_TOKEN` | Optional fixed setup token (otherwise one is generated and printed on first run) |
| `AUTO_UPDATE_TOOLS` | `1` = refresh yt-dlp on start |
| `GOMEMLIMIT` | Set about 80% of the panel's memory limit, e.g. `400MiB` for a 512 MB server |
| `LOG_LEVEL` | `warn` (default) or `debug` |

**Rules the bot must follow so it works on a panel**

- Write **only** inside the data dir (`/home/container`); nothing in `/tmp` that must persist, nothing outside the working directory.
- Look for `ffmpeg` and `yt-dlp` in `./bin` **first**, then in `PATH`.
- **Graceful degradation:** on startup, test each external tool. If `ffmpeg` is missing or doesn't run, disable `/sticker` and `/toimg`; if `yt-dlp` is missing, limit `/dl` to direct file links. Show the state in the dashboard and in `/menu`. The core privacy features need no external tools and always work.
- **`botname doctor` command:** prints version, OS/arch, data dir writability, free disk, tool availability, and whether the DB opens. Users paste it into bug reports and you diagnose in one message.
- **yt-dlp variant:** the standard standalone build expects glibc. On an Alpine/musl image it may not run; yt-dlp also publishes a musl-compatible build. `doctor` will show which works.
- Ask your host which Docker images the egg may use, and whether outbound downloads from GitHub are allowed.
- **CONTRIBUTING.md:** how to add a command (one file, `Register(...)`), how to run tests.
- **GitHub Actions:** `go vet`, `go test`, `golangci-lint`, build release binaries for linux/amd64, arm64, and macOS.
- **Issue templates:** include "version", "log output with debug on", and "steps to reproduce".

---

## 14. Phase 12: Multi-account and hosting (only if you really want it)

**Step A: multi-account on one instance**
- A manager holds `map[accountID]*whatsmeow.Client`.
- whatsmeow's `sqlstore` already supports many devices in one DB (`container.GetAllDevices`). Start a client per stored device on boot.
- Your own tables already have `account_id`, so this mostly works.

**Step B: choose the database**

| Situation | Choice |
|---|---|
| Self-hosting, 1 to about 20 accounts | One SQLite file |
| Hosted, many users | PostgreSQL on the same VPS (fine to start) |
| One SQLite file per user | Avoid at scale: backups, migrations, and file handles get painful |

Keep SQLite and Postgres behind the `Store` interface from Phase 3 so you only write the second backend once.

**Step C: tenant model**
- Add a `users` table (email, password hash) that owns one or more `accounts`.
- Every API query filters by the logged-in user's accounts.
- Per-user quotas: media cache size, concurrent downloads, messages per minute.

**Step D: responsibilities you take on when hosting**
- **Ban risk:** WhatsApp doesn't permit unofficial clients. You'd be putting other people's numbers at risk. Say it clearly in the signup flow.
- **Privacy:** you'd hold session keys and cached message content. Encrypt media and DB at rest, keep retention short, publish a privacy policy, and give users a "delete everything" button.
- **Abuse:** the downloader and send features can be abused; keep rate limits on.
- **Backups:** Postgres dumps plus the media directory.

Honest recommendation: build for self-hosting first. Hosting is a business, not a feature.

---

## 15. Gotchas checklist

- [ ] **Cache media on arrival**, not on delete.
- [ ] **Call `GetQRChannel` before `Connect`.**
- [ ] **LIDs:** WhatsApp is moving to LID-based addressing; sender JIDs may be `@lid` instead of a phone number. Check the "alt" sender fields on `MessageInfo` and map to phone numbers where you display names.
- [ ] **Don't loop on your own messages:** your self-chat forwards will themselves trigger events. Skip messages from yourself to yourself in the cache and away handlers.
- [ ] **Reconnects:** whatsmeow auto-reconnects; don't write your own retry loop on top. Just log `Disconnected` once.
- [ ] **`LoggedOut` event:** mark the account as needing re-pair in the dashboard.
- [ ] **Concurrency:** event handlers run concurrently; protect shared maps with a mutex.
- [ ] **Graceful shutdown:** flush in-flight work, `client.Disconnect()`, close the DB.
- [ ] **Never log message content** at INFO. Keep it for DEBUG only.
- [ ] **Pin the whatsmeow version** in `go.mod` and upgrade deliberately, since protocol changes happen often.

---

## 16. Testing approach

- **Unit tests:** away schedule logic (including midnight wrap), number normalization for `getpp`, currency parsing, settings load/save, SSRF IP checks.
- **Store tests:** run the same test suite against SQLite and Postgres through the interface.
- **Manual test script:** keep a `TESTING.md` with the delete/edit/view-once matrix (text, image, video, voice, sticker; private and group) and tick it before each release.
- **Use a second number** as your sender for real-world tests.

---

## 17. Suggested timeline

| Phase | Rough effort |
|---|---|
| 1. Skeleton + pairing | 1 evening |
| 2. Registry + `/menu` | 1 evening |
| 3. Store + settings | 1 evening |
| 4. Message cache | 1–2 evenings |
| 5–6. Antidelete / antiedit / viewonce | 2–3 evenings |
| 7. Away | 1 evening |
| 8–9. Utility + `/dl` | 3–4 evenings |
| 10. Dashboard | 4–5 evenings |
| 11. Packaging + docs | 2 evenings |
| 12. Multi-account / hosted | optional, later |

**First milestone to aim for:** Phases 1–6. Once antidelete and antiviewonce work reliably, you can already switch off the old bot.

---

## 18. Useful references

- whatsmeow: https://github.com/tulir/whatsmeow (read `mdtest/main.go` in the repo for a working example of nearly every API)
- yt-dlp: https://github.com/yt-dlp/yt-dlp
- Go `embed`: https://pkg.go.dev/embed
