# Build progress

| Phase | Status | Summary |
|---|---|---|
| 0. Bootstrap | done | Go module, entrypoint, Makefile, example config, CI, and ignores added; build, vet, and tests passed. |
| 1. Config and WhatsApp connection | doing | Next implement configuration and logging before the WhatsApp client. |
| 2. Messenger, router, commands | todo | |
| 3. Store and settings | todo | |
| 4. Cache and media pipeline | todo | |
| 5. Antidelete and antiedit | todo | |
| 6. Antiviewonce | todo | |
| 7. Away message | todo | |
| 8. Utilities | todo | |
| 9. Web API | todo | |
| 10. Web UI | todo | |
| 11. Packaging and docs | todo | |
| 12. Hardening | todo | |

- Last command: `make build && ./bin/wagopher --version && make lint && make test && CGO_ENABLED=0 go build ./...`
- Next step: read the Phase 1 connection requirements and implement config and logging.
