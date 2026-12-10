FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/wagopher ./cmd/bot

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates ffmpeg yt-dlp \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --create-home wagopher \
    && mkdir -p /data \
    && chown wagopher:wagopher /data
COPY --from=build /out/wagopher /usr/local/bin/wagopher
USER wagopher
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/wagopher"]
CMD ["--data", "/data", "--host", "0.0.0.0", "--port", "8080"]
