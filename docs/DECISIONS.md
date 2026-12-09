# Decisions

- Use `github.com/0xProgress/wagopher` and `wagopher` as the module and binary names because they match this repository; the master prompt's `wabot` values are template defaults.
- Store `antiviewonce` scope separately from `antiviewonce_mode` (`react` or `auto`), because the guide uses the same setting key for both concepts.
- Treat `cache_media: viewonce_only` as permission for the view-once handler to cache, with the handler responsible for rejecting other media; `inScope` has no message-kind argument.
- Persist view-once forwarding state on each cached row instead of an in-memory set, so duplicate reactions remain suppressed after restarts without an unbounded map.
- Treat equal away-schedule start and end times as an all-day window; an empty schedule remains the explicit way to disable scheduling.
- Use the already-present `rsc.io/qr` encoder for QR images and the public Frankfurter API for exchange rates; cache source-currency rates for one hour with a strict entry cap.
