# Contributing

Small, focused changes are very welcome. Keep things simple, readable, and easy to follow without leaving dead code or duplicate helpers behind.

## Before You Push

```sh
gofmt -w .
go vet ./...
go test ./...
go build ./...

Leave out local SQLite databases (*.db), logs/, secrets, and compiled binaries.
Adding or Changing a Plugin
 * Add or update your plugin in plugins/ using package plugins and register it in init() via plugin.Register(&yourPlugin{}).
 * Implement Name, Description, Category, Usage, DefaultEnabled, DefaultScope, Schema, and Execute.
 * Use getStore() in package plugins when reading or saving store state, and put shared helpers in one place rather than duplicating them across files.
 * Add tests where practical and keep changes easy for another human to review.
