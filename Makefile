.DEFAULT_GOAL := build
.NOTPARALLEL:

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GOLANGCI_LINT_VERSION := v2.16.0
GOLANGCI_LINT := bin/tools/golangci-lint-$(GOLANGCI_LINT_VERSION)
BUF := web/node_modules/.bin/buf
# Written by npm ci, so it stands for an installed web/node_modules.
WEB_DEPS := web/node_modules/.package-lock.json

export NG_CLI_ANALYTICS := false

.PHONY: gen gen-check web build test lint check dev

# Regenerate the Go and TypeScript types from proto/.
gen: $(WEB_DEPS)
	$(BUF) generate

# Fail if the committed generated code differs from a fresh generation. It
# compares directories rather than using git, so it also works before a commit.
# Go ignores directories starting with a dot, so ./... never sees this output.
gen-check: $(WEB_DEPS)
	$(BUF) generate -o bin/.gen-check
	@diff -ru internal/gen bin/.gen-check/internal/gen && \
		diff -ru web/src/gen bin/.gen-check/web/src/gen || \
		{ echo "generated code is out of date: run 'make gen' and keep the result"; exit 1; }

$(WEB_DEPS): web/package.json web/package-lock.json
	cd web && npm ci
	@touch $@

# Build the web app and copy it into the directory that the Go binary embeds.
web: $(WEB_DEPS)
	cd web && npm run build
	@test -f web/dist/browser/index.html
	cp -R web/dist/browser/. internal/webui/dist/

build: web
	CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$(VERSION)" -o bin/fractal ./cmd/fractal

test: $(WEB_DEPS)
	go test -race ./...
	cd web && npm test -- --watch=false

$(GOLANGCI_LINT):
	GOBIN="$(CURDIR)/bin/tools" go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	mv bin/tools/golangci-lint $@

lint: gen-check $(GOLANGCI_LINT) $(WEB_DEPS)
	$(BUF) lint
	$(BUF) format -d --exit-code
	go mod tidy -diff
	$(GOLANGCI_LINT) run ./...
	cd web && npm run lint
	cd web && npm run format:check

check: lint test build

# The Angular dev server on http://localhost:4200 proxies to the Go server on
# 127.0.0.1:8080. Restart to pick up Go changes.
dev: $(WEB_DEPS)
	go build -o bin/fractal-dev ./cmd/fractal
	@FRACTAL_LISTEN=127.0.0.1:8080 FRACTAL_DATA_DIR="$${FRACTAL_DATA_DIR:-$(CURDIR)/.data}" ./bin/fractal-dev serve & pid=$$!; \
	trap 'kill $$pid 2>/dev/null; wait $$pid' EXIT; \
	trap 'exit 130' INT TERM; \
	cd web && npm start
