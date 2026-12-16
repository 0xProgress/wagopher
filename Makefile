.PHONY: build test lint run dist clean

BINARY := bin/wagopher
LDFLAGS := -s -w

build:
	CGO_ENABLED=1 go build -ldflags "$(LDFLAGS)" -o $(BINARY) .

test:
	go test ./...

lint:
	test -z "$$(gofmt -l $$(find . -name '*.go' -not -path './vendor/*'))"
	go vet ./...

run:
	CGO_ENABLED=1 go run .

dist:
	mkdir -p dist
	CGO_ENABLED=1 go build -ldflags "$(LDFLAGS)" -o dist/wagopher .

clean:
	rm -rf bin dist
