# Decisions

- Use `github.com/0xProgress/wagopher` and `wagopher` as the module and binary names because they match this repository; the master prompt's `wabot` values are template defaults.
- Store `antiviewonce` scope separately from `antiviewonce_mode` (`react` or `auto`), because the guide uses the same setting key for both concepts.
- Treat `cache_media: viewonce_only` as permission for the view-once handler to cache, with the handler responsible for rejecting other media; `inScope` has no message-kind argument.
- Persist view-once forwarding state on each cached row instead of an in-memory set, so duplicate reactions remain suppressed after restarts without an unbounded map.
- Treat equal away-schedule start and end times as an all-day window; an empty schedule remains the explicit way to disable scheduling.
- Use the already-present `rsc.io/qr` encoder for QR images and the public Frankfurter API for exchange rates; cache source-currency rates for one hour with a strict entry cap.
- Persist reminders as pending rows and mark them sent in the same transaction that claims them; this provides at-most-once delivery across restarts and prunes sent rows after seven days.
- Keep `/status` and `/ghost` off by default. Status auto-view sends read receipts only for incoming status updates; ghost mode changes the account-wide WhatsApp read-receipt privacy setting.
- Route yt-dlp traffic through a loopback-only HTTP/CONNECT proxy that resolves and rejects non-public addresses for every destination; direct downloads use the same validated, IP-pinned transport.
- Vendor Alpine.js 3.17.6's CSP build rather than its regular runtime-evaluation build; this keeps the embedded UI compatible with the dashboard's strict `script-src 'self'` policy without `unsafe-eval`.
- Persist setup-token digests only, reuse an unconsumed digest across restarts, delete it when redeemed, and issue a new token after account logout so the one-time link survives process restarts without persisting the secret.
- Allow `cache_media: chats` as a scope because the settings schema already includes `cache_media_chats` and the dashboard's specific-chat picker must be able to configure it.
- Keep Pterodactyl tool updates opt-in; `AUTO_UPDATE_TOOLS=1` runs yt-dlp's official self-update at process startup, while ffmpeg is only installed during egg setup because its release artifacts do not have a stable in-place updater.
- Restrict `LOG_LEVEL` to `warn` and `debug`; the default stays quiet, and debug profiling binds only to `127.0.0.1:6060` when the `--debug` flag is explicitly enabled.
