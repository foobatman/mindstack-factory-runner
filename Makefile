# Needs Go 1.24 or later and a C compiler (on a Mac: xcode-select --install).
.PHONY: build test integration

build:
	go build -trimpath -o factory ./cmd/factory

test:
	go vet ./...
	go vet -tags integration ./internal/isolation
	go test -race ./...

# Boots real microVMs: needs a Mac with Apple silicon or Linux with KVM, and a
# built image (./factory image build). Stop "factory run" first.
integration:
	go vet -tags integration ./internal/isolation
	go test -tags integration -count=1 -v -timeout 30m ./internal/isolation
