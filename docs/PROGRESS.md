# Build progress

| Phase | Status | Summary |
|---|---|---|
| 0. Bootstrap | done | Go module, entrypoint, Makefile, example config, CI, and ignores added; build, vet, and tests passed. |
| 1. Config and WhatsApp connection | done | Config precedence/validation, structured logging, pure-Go WhatsApp store, QR/pair-code pairing, reconnect, shutdown, and startup tests are in place. |
| 2. Messenger, router, commands | doing | Messenger abstraction, recover-wrapped ordered event routing, owner-only dispatcher, self-registering `ping`/`menu`/`help`, and unit fakes are implemented; tagged devfake API remains. |
| 3. Store and settings | done | Embedded SQL migration, defaults-off settings, validation, bounded account cache, shared scope helper, `/settings`, and persistence tests are implemented. |
| 4. Cache and media pipeline | todo | |
| 5. Antidelete and antiedit | todo | |
| 6. Antiviewonce | todo | |
| 7. Away message | todo | |
| 8. Utilities | todo | |
| 9. Web API | todo | |
| 10. Web UI | todo | |
| 11. Packaging and docs | todo | |
| 12. Hardening | todo | |

- Last command: `make lint && make test && CGO_ENABLED=0 go build ./...`
- Next step: implement the tagged devfake backend and local-only event-injection API.
