#!/bin/bash
set -euo pipefail

SERVER_DIR="${SERVER_DIR:-/mnt/server}"
REPOSITORY="${GITHUB_REPOSITORY:-0xProgress/wagopher}"
RELEASE_URL="https://github.com/${REPOSITORY}/releases/latest/download"
cd "$SERVER_DIR"
mkdir -p data bin

case "$(uname -m)" in
  x86_64|amd64)
    BINARY="wagopher-linux-amd64"
    YT_DLP="yt-dlp_linux"
    FFMPEG_ARCHIVE="ffmpeg-master-latest-linux64-gpl"
    ;;
  aarch64|arm64)
    BINARY="wagopher-linux-arm64"
    YT_DLP="yt-dlp_linux_aarch64"
    FFMPEG_ARCHIVE="ffmpeg-master-latest-linuxarm64-gpl"
    ;;
  *)
    echo "Unsupported architecture: $(uname -m)" >&2
    exit 1
    ;;
esac

curl -fsSL "${RELEASE_URL}/${BINARY}" -o "$BINARY"
curl -fsSL "${RELEASE_URL}/checksums.txt" -o checksums.txt
grep -F "  ${BINARY}" checksums.txt | sha256sum -c -
chmod 755 "$BINARY"
mv "$BINARY" wagopher
rm -f checksums.txt

if curl -fsSL "https://github.com/yt-dlp/yt-dlp/releases/latest/download/${YT_DLP}" -o bin/yt-dlp.new; then
  chmod 755 bin/yt-dlp.new
  mv bin/yt-dlp.new bin/yt-dlp
else
  echo "Optional yt-dlp download failed; direct public media links remain available."
fi

FFMPEG_URL="https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/${FFMPEG_ARCHIVE}.tar.xz"
if curl -fsSL "$FFMPEG_URL" -o bin/ffmpeg.tar.xz; then
  if tar -xJOf bin/ffmpeg.tar.xz --wildcards '*/bin/ffmpeg' >bin/ffmpeg.new 2>/dev/null; then
    chmod 755 bin/ffmpeg.new
    mv bin/ffmpeg.new bin/ffmpeg
  else
    echo "Optional ffmpeg archive could not be unpacked; sticker commands will be unavailable."
  fi
else
  echo "Optional ffmpeg download failed; sticker commands will be unavailable."
fi
rm -f bin/ffmpeg.tar.xz bin/ffmpeg.new
echo "Wagopher installed. Start it with ./wagopher --data ./data --host 0.0.0.0 --port {{SERVER_PORT}}"
