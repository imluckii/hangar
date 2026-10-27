BINARY := hangar
PKG     := github.com/imluckii/hangar
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

GO ?= go

.PHONY: all build build-web test vet fmt clean run tidy

all: build

# The release artifact is ONE file: build the panel first so go:embed picks
# up web/dist, then compile the binary with it embedded.
build: build-web
	$(GO) build -ldflags "-X main.version=$(VERSION)" -o $(BINARY) ./cmd/hangar

build-web:
	cd web && npm ci && npm run build
	touch web/dist/.placeholder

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
