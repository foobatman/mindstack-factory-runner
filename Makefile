# Needs Go 1.24 or later and a C compiler (on a Mac: xcode-select --install).
.PHONY: build test integration dist check-mac release

VERSION ?= dev

# The control plane that this build connects to when "enroll" is not told another:
# its address, and its key as "factory control-plane enroll-code" prints it. Both
# are public. Without them, enroll needs -url and -key.
CONTROL_PLANE_URL ?=
CONTROL_PLANE_KEY ?=

# Makes ./factory-runner, and ./factory so that "./factory runner ..." works here.
build:
	go build -trimpath -ldflags "-X main.version=$(VERSION) -X main.builtinURL=$(CONTROL_PLANE_URL) -X main.builtinPin=$(CONTROL_PLANE_KEY)" -o factory-runner ./cmd/factory-runner
	rm -f factory && cp packaging/factory factory

# Packs the binary for this machine into dist/, with a checksum.
dist: build
	mkdir -p dist
	tar -czf dist/factory-$(VERSION)-$$(go env GOOS)-$$(go env GOARCH).tar.gz factory factory-runner LICENSE README.md
	cp packaging/factory dist/factory
	cd dist && shasum -a 256 factory factory-$(VERSION)-*.tar.gz > SHA256SUMS

test:
	go vet ./...
	go vet -tags integration ./internal/isolation
	go test -race ./...

# Boots real microVMs: needs a Mac with Apple silicon or Linux with KVM, and a
# built image (./factory runner image build). Stop "factory runner start" first.
integration:
	go vet -tags integration ./internal/isolation
	go test -tags integration -count=1 -v -timeout 30m ./internal/isolation

# Everything pull requests cannot check, because their CI is Linux only: run it on
# an Apple silicon Mac once, before opening one. Needs a built image and no runner running.
# It installs the build with Homebrew and removes it again.
check-mac: VERSION = v$(shell cat VERSION).0-dev.$(shell git rev-parse --short=7 HEAD)
check-mac:
	@test "$$(uname -sm)" = "Darwin arm64" || { echo "check-mac needs an Apple silicon Mac" >&2; exit 1; }
	$(MAKE) test build
	@./factory runner status | grep -q '^runner: not running' || { echo "stop the runner first" >&2; exit 1; }
	$(MAKE) integration
	$(MAKE) dist VERSION=$(VERSION)
	test "$$(./factory runner version)" = "$(VERSION)"
	packaging/homebrew/check.sh $(VERSION) dist

# Publishes the current commit of main from your Mac; it asks before publishing.
release:
	packaging/release.sh
