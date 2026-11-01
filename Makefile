BINARY := hangar
PKG     := github.com/imluckii/hangar
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

GO ?= go

# Build identity, baked in via ldflags: `hangar version` prints all three.
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: all build build-web release test vet fmt clean run tidy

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
# -s -w strip symbol tables (version stays, via ldflags); CGO_ENABLED=0
# makes the binary fully static (pure-Go sqlite) so it runs on any Linux of
# the right arch.
RELEASE_LDFLAGS := -s -w $(LDFLAGS)

# release cross-compiles the two shipped architectures with the panel
# embedded and the git-describe version baked in, then writes a sha256sums
# file next to them:
#   dist/release/hangar_<version>_linux_amd64
#   dist/release/hangar_<version>_linux_arm64
#   dist/release/sha256sums
# VERSION comes from `git describe --tags --always --dirty`; a clean tag
# checkout yields exactly "vX.Y.Z", a dirty tree honestly says so.
# Attach all three files to a GitHub release and install.sh / hangar update
# become fully one-command for strangers.
release: build-web
	@mkdir -p $(RELEASE_DIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(RELEASE_LDFLAGS)" -o $(RELEASE_DIR)/hangar_$(VERSION)_linux_amd64 ./cmd/hangar
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(RELEASE_LDFLAGS)" -o $(RELEASE_DIR)/hangar_$(VERSION)_linux_arm64 ./cmd/hangar
	cd $(RELEASE_DIR) && sha256sum hangar_$(VERSION)_linux_amd64 hangar_$(VERSION)_linux_arm64 > sha256sums
	@echo "release $(VERSION) in $(RELEASE_DIR)/:"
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
