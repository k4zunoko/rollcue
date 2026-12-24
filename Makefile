BINARY := rollcue
PKG := ./cmd/rollcue
VERSION ?= 0.0.1-dev

.PHONY: build test clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/$(BINARY) $(PKG)

test:
	CGO_ENABLED=0 go test -v ./...

clean:
	rm -rf bin/
