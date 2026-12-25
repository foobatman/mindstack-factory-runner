# Needs Go 1.24 or later and a C compiler (on a Mac: xcode-select --install).
.PHONY: build test

build:
	go build -trimpath -o factory ./cmd/factory

test:
	go vet ./...
	go test -race ./...
