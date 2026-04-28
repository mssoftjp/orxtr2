.PHONY: build install test cover lint deps ci hooks tools release-check release-smoke release-archive

GO ?= go
PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
BIN ?= $(CURDIR)/orxtr2
DIST_DIR ?= $(CURDIR)/dist
VERSION ?= $(shell sed -n '1p' VERSION 2>/dev/null)
COMMIT ?=
DATE ?=
GOOS ?=
GOARCH ?=
GOLANGCI_LINT_VERSION ?= v2.11.4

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

ci:
	./scripts/ci.sh

tools:
	$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

hooks:
	git config core.hooksPath .githooks

release-check:
	./scripts/check-release-ready.sh

release-smoke:
	@base_version="$(VERSION)"; \
	case "$$base_version" in v*) version="$$base_version-smoke" ;; *) version="v$$base_version-smoke" ;; esac; \
	goos="$${GOOS:-$$($(GO) env GOOS)}"; \
	goarch="$${GOARCH:-$$($(GO) env GOARCH)}"; \
	echo "release smoke: $$version $$goos/$$goarch"; \
	$(MAKE) release-archive VERSION="$$version" GOOS="$$goos" GOARCH="$$goarch" DIST_DIR="$(DIST_DIR)/smoke"

release-archive:
	@[ -n "$(VERSION)" ] || (echo "VERSION is required, e.g. make release-archive VERSION=v0.1.0 GOOS=darwin GOARCH=arm64" >&2; exit 1)
	@[ -n "$(GOOS)" ] || (echo "GOOS is required" >&2; exit 1)
	@[ -n "$(GOARCH)" ] || (echo "GOARCH is required" >&2; exit 1)
	mkdir -p "$(DIST_DIR)"
	GO="$(GO)" GOOS="$(GOOS)" GOARCH="$(GOARCH)" VERSION="$(VERSION)" COMMIT="$(COMMIT)" DATE="$(DATE)" \
		./scripts/build.sh --output "$(DIST_DIR)/orxtr2_$(VERSION)_$(GOOS)_$(GOARCH)"
	tar -C "$(DIST_DIR)" -czf "$(DIST_DIR)/orxtr2_$(VERSION)_$(GOOS)_$(GOARCH).tar.gz" "orxtr2_$(VERSION)_$(GOOS)_$(GOARCH)"
