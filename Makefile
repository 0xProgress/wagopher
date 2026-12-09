.PHONY: build test lint run dist clean

BINARY := bin/wagopher
VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/bot

test:
	CGO_ENABLED=0 go test ./...

lint:
	test -z "$$(gofmt -l $$(find . -name '*.go' -not -path './vendor/*'))"
	CGO_ENABLED=0 go vet ./...

run:
	CGO_ENABLED=0 go run ./cmd/bot

dist:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/wagopher-linux-amd64 ./cmd/bot
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/wagopher-linux-arm64 ./cmd/bot
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/wagopher-windows-amd64.exe ./cmd/bot

clean:
	rm -rf bin dist
