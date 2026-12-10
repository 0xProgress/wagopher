#!/bin/sh
set -eu

if [ "${AUTO_UPDATE_TOOLS:-0}" = "1" ] && [ -x ./bin/yt-dlp ]; then
  if ! ./bin/yt-dlp -U >/dev/null 2>&1; then
    echo "Optional yt-dlp update failed; continuing with the installed version."
  fi
fi

exec ./wagopher --data ./data --host 0.0.0.0 --port "${SERVER_PORT}"
