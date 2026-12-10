# Wagopher

Wagopher is a lightweight WhatsApp personal-account bot written in Go with an
offline-capable embedded dashboard. It is for piloting your own account, not
moderating groups. Use of unofficial WhatsApp clients can result in account
restrictions or bans; use a secondary account first and proceed at your own
risk.

## Quick start

Requires Go 1.26 or newer.

```sh
git clone https://github.com/0xProgress/wagopher.git
cd wagopher
CGO_ENABLED=0 go run ./cmd/bot
```

Open the one-time setup URL printed by the process, link your own WhatsApp
account, then sign in to the dashboard. The dashboard binds to `127.0.0.1:8080`
by default. For a release binary, download the asset for your OS and
architecture, then run `./wagopher` (or `wagopher.exe` on Windows).

Useful commands:

```sh
make build
./bin/wagopher doctor
CGO_ENABLED=0 go test ./...
```

`--debug` enables debug logs and a localhost-only Go profiler at
`http://127.0.0.1:6060/debug/pprof/`.

Configuration can be supplied with flags, environment variables, or
`config.example.yaml`. Use `--host 0.0.0.0 --port <port>` only when the host
requires it; protect the dashboard with a trusted HTTPS proxy or private
network. Pterodactyl panels commonly expose plain HTTP, so dashboard cookies
and data are not encrypted in transit unless HTTPS is configured in front.

## Features and privacy

All privacy features start off. Settings and cached message metadata are stored
in the data directory's SQLite database; cached media is private to the
instance, bounded, and expires according to the configured retention. Review
the settings before enabling a feature and keep the data directory private.
The bot does not guarantee that WhatsApp will preserve message or account
availability.

`ffmpeg` enables `/sticker` and `/toimg`. `yt-dlp` enables supported website
downloads for `/dl`; direct public media downloads remain available without
it. Both tools are optional and are looked up in `./bin` before `PATH`.

## Docker

```sh
docker build -t wagopher .
mkdir -p data
docker run --name wagopher --restart unless-stopped \
  -v "$PWD/data:/data" -p 127.0.0.1:8080:8080 wagopher
```

The image includes ffmpeg and yt-dlp. The mounted data directory contains the
WhatsApp session and settings; back it up securely. Do not publish port 8080
directly to an untrusted network.

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md), [docs/TESTING.md](docs/TESTING.md),
[docs/DECISIONS.md](docs/DECISIONS.md), and the build specifications under
`docs/`. WhatsApp event semantics and account behavior must be verified with a
real phone before relying on them.

## License

This project is intended to be distributed under AGPL-3.0-only. The full
license text is not currently included in this checkout; see
`docs/BLOCKERS.md`.
