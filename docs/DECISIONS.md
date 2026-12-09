# Decisions

- Use `github.com/0xProgress/wagopher` and `wagopher` as the module and binary names because they match this repository; the master prompt's `wabot` values are template defaults.
- Store `antiviewonce` scope separately from `antiviewonce_mode` (`react` or `auto`), because the guide uses the same setting key for both concepts.
- Treat `cache_media: viewonce_only` as permission for the view-once handler to cache, with the handler responsible for rejecting other media; `inScope` has no message-kind argument.
