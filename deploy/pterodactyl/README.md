# Pterodactyl deployment

Run `bash install.sh` in the egg's install script (root context, working
directory `/mnt/server`). It fetches the latest Wagopher Linux release for
amd64 or arm64, verifies the binary checksum, and attempts optional static
downloads for yt-dlp and ffmpeg. Missing optional tools do not fail install.

Copy the `egg-variables.json` variables into the egg and use this startup
command:

```sh
/bin/sh ./start.sh
```

The wrapper uses the allocated `SERVER_PORT`, binds the dashboard to
`0.0.0.0`, and optionally updates yt-dlp when `AUTO_UPDATE_TOOLS=1`. Set
`GOMEMLIMIT` to roughly 80% of the panel memory allocation. The panel commonly
uses plain HTTP; only expose the dashboard through a trusted network or a
TLS-terminating proxy. Keep the persistent `data/` directory private and
back it up before upgrades.

The install script depends on outbound access to GitHub releases. Tool
downloads are optional, but the Wagopher release binary and checksum are
required.
