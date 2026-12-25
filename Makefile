# Needs Go 1.24 or later and a C compiler (on a Mac: xcode-select --install).
.PHONY: build test integration dist

VERSION ?= dev

build:
	go build -trimpath -ldflags "-X main.version=$(VERSION)" -o factory ./cmd/factory

# Packs the binary for this machine into dist/, with a checksum.
dist: build
	mkdir -p dist
	tar -czf dist/factory-$(VERSION)-$$(go env GOOS)-$$(go env GOARCH).tar.gz factory LICENSE README.md
	cd dist && shasum -a 256 factory-$(VERSION)-*.tar.gz > SHA256SUMS

test:
	go vet ./...
	go vet -tags integration ./internal/isolation
	go test -race ./...

# Boots real microVMs: needs a Mac with Apple silicon or Linux with KVM, and a
# built image (./factory image build). Stop "factory run" first.
integration:
	go vet -tags integration ./internal/isolation
	go test -tags integration -count=1 -v -timeout 30m ./internal/isolation
