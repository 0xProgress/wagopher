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
| 8. Utilities | doing | Added `/time`, `/qr`, and `/currency` with timezone resolution, bounded image sends, an hourly rate cache, and unit tests. |
| 9. Web API | todo | |
| 10. Web UI | todo | |
| 11. Packaging and docs | todo | |
| 12. Hardening | todo | |

- Last command: `gofmt -w internal/cmds/time.go internal/cmds/qr.go internal/cmds/currency.go internal/cmds/utilities_test.go internal/wa/messenger.go && go test ./... && go vet ./...`
- Note: a live-process devfake media smoke run was correctly paused by the 90% disk watermark (runner filesystem was 93% full); deterministic component-level fake end-to-end media tests pass with a simulated low-usage filesystem.
- Manual test: enable `/away on`, set `/away schedule 22:00-07:00`, and message the linked account from another phone both inside and outside that local-time window; repeat within the cooldown and after it expires.
- Next step: implement `/getpp` with normalized phone numbers and bounded profile-image retrieval.
