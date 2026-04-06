.PHONY: build install test cover lint deps ci hooks release-archive

GO ?= go
PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
BIN ?= $(CURDIR)/orxtr2
DIST_DIR ?= $(CURDIR)/dist
VERSION ?=
COMMIT ?=
DATE ?=
GOOS ?=
GOARCH ?=

build:
	GO="$(GO)" GOOS="$(GOOS)" GOARCH="$(GOARCH)" VERSION="$(VERSION)" COMMIT="$(COMMIT)" DATE="$(DATE)" \
		./scripts/build.sh --output "$(BIN)"

install:
	GO="$(GO)" GOOS="$(GOOS)" GOARCH="$(GOARCH)" VERSION="$(VERSION)" COMMIT="$(COMMIT)" DATE="$(DATE)" \
		./scripts/install.sh --bindir "$(BINDIR)"

test:
	$(GO) test ./... -count=1 -timeout=240s

cover:
	$(GO) test -p 1 ./... -coverprofile=coverage.out -count=1 -timeout=240s

lint:
	golangci-lint run --timeout=5m ./...

deps:
	GO="$(GO)" ./scripts/check-go-mod-clean.sh

ci: lint test deps

hooks:
	git config core.hooksPath .githooks

release-archive:
	@[ -n "$(VERSION)" ] || (echo "VERSION is required, e.g. make release-archive VERSION=v0.1.0 GOOS=darwin GOARCH=arm64" >&2; exit 1)
	@[ -n "$(GOOS)" ] || (echo "GOOS is required" >&2; exit 1)
	@[ -n "$(GOARCH)" ] || (echo "GOARCH is required" >&2; exit 1)
	mkdir -p "$(DIST_DIR)"
	GO="$(GO)" GOOS="$(GOOS)" GOARCH="$(GOARCH)" VERSION="$(VERSION)" COMMIT="$(COMMIT)" DATE="$(DATE)" \
		./scripts/build.sh --output "$(DIST_DIR)/orxtr2_$(VERSION)_$(GOOS)_$(GOARCH)"
	tar -C "$(DIST_DIR)" -czf "$(DIST_DIR)/orxtr2_$(VERSION)_$(GOOS)_$(GOARCH).tar.gz" "orxtr2_$(VERSION)_$(GOOS)_$(GOARCH)"
