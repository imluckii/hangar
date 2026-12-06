BINARY := hangar
PKG     := github.com/imluckii/hangar
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

GO ?= go

# Build identity, baked in via ldflags: `hangar version` prints all three.
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: all build build-web release release-check test vet fmt clean run tidy

all: build

# The release artifact is ONE file: build the panel first so go:embed picks
# up web/dist, then compile the binary with it embedded.
build: build-web
	$(GO) build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/hangar

build-web:
	cd web && npm ci && npm run build
	@# vite wipes web/dist on every build; recreate the tracked placeholder
	@# (with its content) so go:embed stays satisfiable and the tree clean.
	@printf '%s\n' \
	  'dist is the Vite build output (index.html + hashed assets/), produced by' \
	  '`make build-web` (npm ci + npm run build). The .placeholder file keeps' \
	  '`go:embed all:dist` in web/embed.go satisfiable on a fresh checkout before' \
	  'the first web build; the real build output is gitignored and lands here.' \
	  > web/dist/.placeholder

RELEASE_DIR := dist/release

# A release is cut from exactly one stable tag on a clean tree. The tag is the
# release identity: install.sh and `hangar update` look the version up by
# release name, so a `git describe` name like v1.0.0-206-gabc1234 (untagged or
# overridden VERSION) would build artifacts nobody can discover. These are
# read once at parse time and re-checked in release-check.
STABLE_TAG_RE  := ^v[0-9]+\.[0-9]+\.[0-9]+$$
RELEASE_TAG    := $(shell git describe --tags --exact-match 2>/dev/null)
RELEASE_COMMIT := $(shell git rev-parse --short=7 HEAD 2>/dev/null)
VERSION_ORIGIN := $(origin VERSION)

release-check:
	@set -eu; \
	  tag='$(RELEASE_TAG)'; \
	  if [ -z "$$tag" ]; then \
	    echo "make release: HEAD is not tagged; tag it vX.Y.Z and retry (dev builds can use 'make build')" >&2; \
	    exit 1; \
	  fi; \
	  if ! printf '%s\n' "$$tag" | grep -Eqx '$(STABLE_TAG_RE)'; then \
	    echo "make release: tag '$$tag' is not a stable vX.Y.Z release tag" >&2; \
	    exit 1; \
	  fi; \
	  if [ '$(VERSION_ORIGIN)' != 'file' ]; then \
	    echo "make release: VERSION was substituted ('$(VERSION)'); a release takes its version from the tag" >&2; \
	    exit 1; \
	  fi; \
	  if [ -n "$$(git status --porcelain)" ]; then \
	    echo "make release: working tree is dirty; commit or stash first" >&2; \
	    git status --short >&2; \
	    exit 1; \
	  fi; \
	  echo "release-check: $$tag on $(RELEASE_COMMIT), clean tree"

# release cross-compiles the two shipped architectures with the panel
# embedded and the tag/commit baked in, then writes a sha256sums file next to
# them:
#   dist/release/hangar_<tag>_linux_amd64
#   dist/release/hangar_<tag>_linux_arm64
#   dist/release/sha256sums
# It refuses to run unless HEAD carries a stable vX.Y.Z tag and the tree is
# clean, so publication is one path: push the tag and let
# .github/workflows/release.yml build and attach these files. GitHub Actions
# additionally verifies the ELF architecture and both `version` outputs and
# bundles install.sh with the docs worker's LICENSE and THIRD-PARTY.md.
release:
	@$(MAKE) --no-print-directory release-check
	@$(MAKE) --no-print-directory build-web
	@mkdir -p $(RELEASE_DIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(RELEASE_TAG) -X main.commit=$(RELEASE_COMMIT) -X main.date=$(DATE)" -o $(RELEASE_DIR)/hangar_$(RELEASE_TAG)_linux_amd64 ./cmd/hangar
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(RELEASE_TAG) -X main.commit=$(RELEASE_COMMIT) -X main.date=$(DATE)" -o $(RELEASE_DIR)/hangar_$(RELEASE_TAG)_linux_arm64 ./cmd/hangar
	cd $(RELEASE_DIR) && sha256sum hangar_$(RELEASE_TAG)_linux_amd64 hangar_$(RELEASE_TAG)_linux_arm64 > sha256sums
	@echo "release $(RELEASE_TAG) in $(RELEASE_DIR)/:"
	@ls -la $(RELEASE_DIR)

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

run: build
	./$(BINARY) serve

# Keep web/dist/.placeholder — go:embed in web/embed.go needs the directory.
clean:
	rm -f $(BINARY) coverage.out
	rm -rf dist
	rm -rf web/dist/assets web/dist/index.html

tidy:
	$(GO) mod tidy
