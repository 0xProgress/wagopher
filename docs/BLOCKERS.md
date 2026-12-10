# Blockers and external verification

- **AGPL license text:** no `LICENSE` file exists in the checkout, and the
  official license could not be fetched because DNS/network access is
  unavailable. The project metadata and source use the AGPL-3.0-only
  identifier; add the official license text before publishing a release.
- **Real WhatsApp behavior:** pairing, OTP delivery, privacy forwarding,
  status handling, and account restrictions require a real phone and a
  secondary sender account. See `docs/TESTING.md`.
- **Deployment environments:** the Pterodactyl installer and Docker image were
  not run in clean amd64/arm64 panel containers. Their release downloads and
  optional static tool URLs require external access and verification.
- **Long-duration hardening:** no 24-hour/72-hour soak, panel memory-limit
  flood test, or restore-from-backup exercise was run in this session.
- **Security tooling:** `govulncheck` and `golangci-lint` were not run; the
  requested validation scope for this task was build, vet, and tests.
- **Dashboard screenshots:** deferred until the end of the task and not
  captured in this run.
