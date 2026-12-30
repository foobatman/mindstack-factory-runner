# Needs Go 1.24 or later and a C compiler (on a Mac: xcode-select --install).
.PHONY: build test integration dist pkg check-mac release

VERSION ?= dev

# The control plane that this build connects to when "enroll" is not told another:
# its address, and its key as "factory control-plane enroll-code" prints it. Both
# are public. Without them, enroll needs -url and -key.
CONTROL_PLANE_URL ?=
CONTROL_PLANE_KEY ?=

# Makes ./factory-runner. The "factory" command, which runs it as "factory runner",
# is in github.com/foobatman/homebrew-factory.
build:
	go build -trimpath -ldflags "-X main.version=$(VERSION) -X main.builtinURL=$(CONTROL_PLANE_URL) -X main.builtinPin=$(CONTROL_PLANE_KEY)" -o factory-runner ./cmd/factory-runner

# Packs the binary for this machine into dist/, with a checksum.
dist: build
	rm -rf dist && mkdir dist
	tar -czf dist/factory-runner-$$(go env GOOS)-$$(go env GOARCH).tar.gz factory-runner LICENSE README.md
	cd dist && shasum -a 256 *.tar.gz > SHA256SUMS

# Packs the Mac app and its installer, dist/factory-runner-darwin-arm64.pkg, for an
# Apple silicon Mac. It is signed only if packaging/pkg.sh is told how.
pkg: build
	packaging/pkg.sh $(VERSION)

test:
	go vet ./...
	go vet -tags integration ./internal/isolation
	go test -race ./...

# Boots real microVMs: needs a Mac with Apple silicon or Linux with KVM, and a
# built image (./factory-runner image build). Stop "factory runner start" first.
integration:
	go vet -tags integration ./internal/isolation
	go test -tags integration -count=1 -v -timeout 30m ./internal/isolation

# Everything pull requests cannot check, because their CI is Linux only: run it on
# an Apple silicon Mac once, before opening one. Needs a built image and no runner running.
# It installs the build into a temporary folder.
check-mac: VERSION = v$(shell cat VERSION).0-dev.$(shell git rev-parse --short=7 HEAD)
check-mac:
	@test "$$(uname -sm)" = "Darwin arm64" || { echo "check-mac needs an Apple silicon Mac" >&2; exit 1; }
	$(MAKE) test build
	@./factory-runner status | grep -q '^runner: not running' || { echo "stop the runner first" >&2; exit 1; }
	$(MAKE) integration
	$(MAKE) dist VERSION=$(VERSION)
	$(MAKE) pkg VERSION=$(VERSION)
	test "$$(./factory-runner version)" = "$(VERSION)"
	packaging/check.sh $(VERSION)
	packaging/check-pkg.sh $(VERSION)

# Publishes the current commit of main from your Mac; it asks before publishing.
release:
	packaging/release.sh
