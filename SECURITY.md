# Security Policy

`wagopher` connects to an unofficial WhatsApp client and stores session state, settings, and optional cached messages/media locally.

## Keeping Your Setup Safe

- **Don't expose `:8080` raw to the public internet:** Keep it local, behind Tailscale or a private network, or fronted by HTTPS.
- **Protect your data directory:** Your SQLite database, session files, and media cache are sensitive—keep backups private and avoid running `passwd` in group chats.
- **Keep `wagopher` updated:** Run recent builds and pull security fixes when they land.

## Reporting Issues

Please report security issues privately through GitHub's security advisory / private vulnerability reporting rather than opening a public issue with exploit details. When reporting, leave out real phone numbers, message text, session files, and tokens.
