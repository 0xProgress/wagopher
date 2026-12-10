# Contributing

Contributions are welcome. Keep changes focused and preserve the project rules
in `.github/copilot-instructions.md`.

## Development checks

Go 1.26 or newer is required. Before submitting a change, run:

```sh
gofmt -w <changed-go-files>
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go build ./...
```

Do not include runtime data, SQLite databases, secrets, or generated binaries.
For changes involving WhatsApp behavior, add tests using the `Messenger` or
fake backend rather than a live account.

## Adding a command

1. Add one file in `internal/cmds`.
2. Register the command from `init()` using `Register(&Command{...})`.
3. Provide `Name`, `Aliases`, `Category`, `Summary`, `Usage`, `Examples`, and
   a bounded handler. Commands needing WhatsApp use the existing messenger
   interface; heavy work must be queued.
4. Add table-driven tests and keep `/menu`, `/help`, and dashboard metadata
   generated from the registry.

Settings changes belong in the store's validation/defaults and a new embedded
SQL migration when a schema change is needed. Never edit an existing migration.

## Pull requests

Explain the behavior change, tests run, and any real-phone steps still needed.
Do not include message content, login codes, setup tokens, phone numbers, or
database files in examples or logs.
