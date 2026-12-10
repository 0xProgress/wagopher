# Build progress

| Phase | Status | Summary |
|---|---|---|
| 0. Bootstrap | done | Go module, entrypoint, Makefile, example config, CI, and ignores added; build, vet, and tests passed. |
| 1. Config and WhatsApp connection | done | Config precedence/validation, structured logging, pure-Go WhatsApp store, QR/pair-code pairing, reconnect, shutdown, and startup tests are in place. |
| 2. Messenger, router, commands | done | Messenger abstraction, recover-wrapped ordered routing, owner-only dispatcher, self-registering `ping`/`menu`/`help`, and a `devfake`-tagged loopback API for pairing, text-event injection, and outbox inspection are implemented. Feature-specific fake event forms will be added with their feature phases. |
| 3. Store and settings | done | Embedded SQL migration, defaults-off settings, validation, bounded account cache, shared scope helper, `/settings`, and persistence tests are implemented. |
| 4. Cache and media pipeline | done | Settings-gated message persistence, two bounded streaming workers, generated private media files, per-file and total-disk caps, TTL janitor, startup/hourly reconciliation, startup temp cleanup, and cache tests are implemented. |
| 5. Antidelete and antiedit | done | Verified revoke/edit event shapes, scope-gated cache lookup, bounded async forwarding, 25 MB `UploadReader` media sends, and capped/cleaned edit history. Fake API injection and text smoke tests pass. Real WhatsApp event semantics and media forwarding still require a phone. |
| 6. Antiviewonce | done | Detects whatsmeow wrappers and image/video/audio flags; stores only in-scope, policy-enabled media; supports auto and matching-owner-reaction forwarding with persisted duplicate prevention and expiry notices. Fake API end-to-end tests pass. Real WhatsApp behaviour remains unverified. |
| 7. Away message | done | Private/group scope filtering, timezone-aware schedules, randomized bounded worker, atomic per-chat cooldown persistence, `/away` settings command, and fake-backed schedule/cooldown tests. Phone-level delivery still requires manual verification. |
| 8. Utilities | done | Completed `/time`, `/qr`, `/currency`, `/getpp`, `/sticker`, `/toimg`, `/calc`, `/remind`, `/save`, `/status`, `/ghost`, and `/dl`; added persisted reminders, bounded workers, WhatsApp media send support, and SSRF-safe direct/yt-dlp networking tests. |
| 9. Web API | done | Embedded dashboard endpoints, WhatsApp OTP authentication, hashed one-time setup token, hashed sessions, CSRF, rate limits, SSE, settings, chats, stats, logs, pairing, account, and authorization-number APIs are implemented. |
| 10. Web UI | done | Completed the existing Login, Setup, Overview, Privacy, Utility, Commands, Logs, and Account views with autosave rollback, dashboard loading/retry feedback, safe system-theme fallback, cache-size confirmation, connection status, focus visibility, and reduced-motion support. |
| 11. Packaging and docs | done | Added `doctor`, startup tool probes and graceful ffmpeg degradation, dashboard/menu tool reporting, Docker/Pterodactyl files, release workflow, issue/funding metadata, and README/CONTRIBUTING/SECURITY/TESTING docs. The official license text is blocked by unavailable network access and is recorded in BLOCKERS. |
| 12. Hardening | doing | Walking pre-release checks, adding debug-only localhost pprof, and recording verified work versus real-phone/external deployment tasks in REPORT. |

- Last command: `gofmt -w ... && CGO_ENABLED=0 go build ./... && CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test ./... && node --check internal/web/ui/app.js`
- Note: a live-process devfake media smoke run was correctly paused by the 90% disk watermark (runner filesystem was 93% full); deterministic component-level fake end-to-end media tests pass with a simulated low-usage filesystem.
- Manual test: enable `/away on`, set `/away schedule 22:00-07:00`, and message the linked account from another phone both inside and outside that local-time window; repeat within the cooldown and after it expires.
- Manual test: reply to an image and a short video with `/sticker`, reply to a sticker with `/toimg`, reply to a status with `/save`, schedule `/remind 1m check in`, toggle `/status on|off` and `/ghost on|off`, and try `/dl` with a direct public media link and an unsupported/private URL. The devfake smoke verifies `/calc` dispatch; real WhatsApp media/status behavior still needs a phone.
- Next step: implement localhost-only pprof behind `--debug`, review remaining pre-release checklist gaps, and finalize `docs/REPORT.md` / `docs/BLOCKERS.md`.
