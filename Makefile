BINARY := hangar
PKG     := github.com/imluckii/hangar
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

GO ?= go

.PHONY: all build test vet fmt clean run tidy

all: build

build:
	$(GO) build -ldflags "-X main.version=$(VERSION)" -o $(BINARY) ./cmd/hangar

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

run: build
	./$(BINARY) serve

clean:
	rm -f $(BINARY) coverage.out
	rm -rf dist

tidy:
	$(GO) mod tidy
