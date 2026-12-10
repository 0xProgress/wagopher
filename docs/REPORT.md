# Phase 10–12 completion report

## Delivered

- Completed the embedded dashboard interactions for Login, Setup, Overview,
  Privacy, Utility, Commands, Logs, and Account. Settings save optimistically
  and revert after a failed request; dashboard fetches have retry feedback.
- Added optional `ffmpeg`/`yt-dlp` detection at startup and in `wagopher doctor`.
  Missing ffmpeg disables `/sticker` and `/toimg` with a clear response and is
  shown in `/menu`, the dashboard, and diagnostic output. Direct downloads
  remain available when yt-dlp is missing.
- Added a multi-stage Dockerfile, Pterodactyl install/start scripts and egg
  variables, tag-based release workflow with checksums, issue templates,
  funding metadata, README, contributor/security docs, and real-phone test
  matrix.
- Added `LOG_LEVEL=warn|debug` and localhost-only pprof on port 6060 when
  `--debug` is enabled.

## Verification run

`CGO_ENABLED=0 go build ./...`, `CGO_ENABLED=0 go vet ./...`,
`CGO_ENABLED=0 go test ./...`, and `node --check internal/web/ui/app.js`
passed. The doctor report test covers writable data, SQLite, disk reporting,
and dashboard port checks.

The Docker image, release workflow, and Pterodactyl installer were not run
against external infrastructure. `govulncheck`, `golangci-lint`, screenshots,
and a long soak were not run; see `docs/BLOCKERS.md`.

## Pre-release checklist disposition

| Checklist item | Result |
|---|---|
| Idle/peak RSS and 72-hour disk soak | Not measured; owner run documented in `docs/PERFORMANCE.md`. |
| Janitor expiry/orphan/missing-file behavior | Existing cache tests pass; no separate long-duration orphan-file run was performed. |
| Subprocess timeouts and size/duration caps | Present in bounded media workers; no separate runtime stress test. |
| Shell-string subprocess execution | No application subprocess shell invocation found during review. |
| SSRF private-address, redirect, and DNS-rebinding tests | Covered by downloader tests, including private redirect and second-resolution rebinding cases; test suite passes. |
| Command panic recovery | Covered by existing dispatcher tests; test suite passes. |
| Session restart persistence | Settings persistence tests pass; WhatsApp session continuity requires a real linked account. |
| SQLite backup and restore | Not tested; there is no automated backup workflow. |
| Migrations from initial schema | Embedded migrations and SQLite tests pass. |
| Loopback default and auth rate limiting | Loopback default and auth tests are present; suite passes. |
| README risk and data-storage notice | Documented. |
| Ignore data, databases, and secrets | `.gitignore` covers runtime data, SQLite files, and `config.yaml`. |
| CI and vulnerability scan | Local build/vet/tests pass; CI and `govulncheck` were not run here. |
| Real delete/edit/view-once matrix | Not run; see `docs/TESTING.md`. |
| Defaults-off and every scope on a phone | Defaults and scope unit tests pass; complete per-feature phone matrix not run. |
| linux/amd64, linux/arm64, Windows release starts | Release workflow defines the targets; cross-build/start checks were not run here. |
| Fresh Pterodactyl install on both architectures | Not run; external downloads and clean panel containers are required. |
| Missing media tools and doctor in a panel | Missing-tool dispatch and doctor tests pass locally; panel validation is pending. |
| `GOMEMLIMIT` panel flood test | Not run; see `docs/PERFORMANCE.md`. |
| Dashboard screenshots at requested sizes/themes | Not captured in this run. |

The remaining items are recorded as unchecked rather than inferred from unit
tests; see `docs/BLOCKERS.md`.

## Required real-phone tests

Before relying on a release, run every item in `docs/TESTING.md` using a
secondary sender. In particular:

1. Run `./bin/wagopher --data ./data --host 127.0.0.1 --port 8080`, open the
   console setup URL, and verify QR and phone-code pairing.
2. Verify dashboard OTP request, wrong/expired/reused code rejection, settings
   persistence, reconnect, unlink, and setup-token recovery.
3. Test delete/edit/view-once behavior for text, image, video, voice, and
   sticker messages in private chats and groups, with each scope and mode.
4. Verify away schedules/cooldowns and the `/getpp`, `/sticker`, `/toimg`,
   `/save`, `/dl`, `/remind`, and status utilities.
5. Restart the bot and confirm linked-session persistence, defaults-off
   behavior, and quiet handling of common failures.

## Remaining risks and limitations

The external license text is absent, external release/install asset URLs are
unverified, and real WhatsApp semantics and long-duration resource behavior
remain untested. Do not expose the dashboard on plain HTTP to an untrusted
network; panel deployments need private access or a TLS-terminating proxy.
The source is marked AGPL-3.0-only, but the official `LICENSE` file must be
added before public release.

## Run modes

- **Development:** `CGO_ENABLED=0 go run ./cmd/bot`
- **Docker:** `docker build -t wagopher .` then mount persistent storage at
  `/data` and publish the dashboard only on a trusted network.
- **Pterodactyl:** run `bash deploy/pterodactyl/install.sh`, import
  `deploy/pterodactyl/egg-variables.json`, and use `/bin/sh ./start.sh`.
