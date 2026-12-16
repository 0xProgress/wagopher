# wagopher

A personal WhatsApp bot written in Go with a web dashboard, built to keep things light and under your control. Because it uses an unofficial client on top of `whatsmeow`, test on a secondary number first—WhatsApp can still rate-limit or restrict accounts.

## How to Run It

From the project root (`go run main.go` starts the bot and web UI together):

```sh
go run main.go
```

By default, it opens SQLite at wagopher.db, writes rotating 6-hour JSON logs under logs/, and listens on :8080.
Helpful flags and environment variables:
 * -db / WAGOPHER_DB — SQLite path (default: wagopher.db)
 * -addr / WAGOPHER_ADDR — HTTP listen address (default: :8080)
 * -log-dir / WAGOPHER_LOG_DIR — log directory (default: logs)
 * -log-max-mb — max log size in MiB before splitting within a 6-hour window (default: 10)
 * -log-stdout — mirror logs to stdout as well as files
What's Inside
 * Commands & passive handlers (plugins/): away, clear, dl, ghost, status, antiviewonce, antidelete, antiedit, settings, passwd, getpp, save, sticker, and toimg.
 * Media & extras: ffmpeg is needed for sticker and toimg (and audio extraction in dl); yt-dlp is used by dl and X/Twitter sticker sources (and can auto-install if enabled).
 * Web dashboard: Manage accounts, settings, and plugin configs from :8080, or update account settings and your dashboard password directly in chat (settings, passwd).
