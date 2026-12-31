.DEFAULT_GOAL := build
.NOTPARALLEL:

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GOLANGCI_LINT_VERSION := v2.16.0
GOLANGCI_LINT := bin/tools/golangci-lint-$(GOLANGCI_LINT_VERSION)
BUF := web/node_modules/.bin/buf
# Written by npm ci, so it stands for an installed web/node_modules.
WEB_DEPS := web/node_modules/.package-lock.json
E2E_DEPS := e2e/node_modules/.package-lock.json

# The DASH schema (ISO/IEC 23009-1) that the manifest tests check against. It is
# downloaded rather than committed.
DASH_SCHEMA_COMMIT := 169fbd39c703b647bb107f4dc9e7c4b16aeb3531
DASH_SCHEMA_SHA256 := 36c6ef7970507f2e46bc8a5d8ba095d102bca40ed4bd159b06b809b2ba072585
DASH_SCHEMA := bin/tools/dash-$(DASH_SCHEMA_COMMIT)/DASH-MPD.xsd

export NG_CLI_ANALYTICS := false

.PHONY: gen gen-check web build test lint check dev dash-schema e2e load release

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

$(E2E_DEPS): e2e/package.json e2e/package-lock.json
	cd e2e && npm ci
	@touch $@

# Build the web app and copy it into the directory that the Go binary embeds.
web: $(WEB_DEPS)
	cd web && npm run build
	@test -f web/dist/browser/index.html
	find internal/webui/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R web/dist/browser/. internal/webui/dist/

build: web
	CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$(VERSION)" -o bin/fractal ./cmd/fractal

# The archives of a release, and their checksums, in dist/.
RELEASE_PLATFORMS := linux/amd64 linux/arm64 windows/amd64 windows/arm64

release: web
	rm -rf dist
	mkdir -p dist
	set -e; for platform in $(RELEASE_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; name=fractal-$(VERSION)-$$os-$$arch; \
		exe=fractal; if [ $$os = windows ]; then exe=fractal.exe; fi; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath \
			-ldflags "-s -w -X main.version=$(VERSION)" -o dist/$$name/$$exe ./cmd/fractal; \
		cp README.md dist/$$name/; \
		if [ $$os = windows ]; then (cd dist && python3 -I -m zipfile -c $$name.zip $$name); \
		else tar -C dist -czf dist/$$name.tar.gz $$name; fi; \
		rm -r dist/$$name; \
	done
	cd dist && sha256sum *.tar.gz *.zip > SHA256SUMS

dash-schema: $(DASH_SCHEMA)

# The schema imports xlink.xsd from the W3C; a copy of our own that declares the
# same attributes stands in, so that validating needs no network.
$(DASH_SCHEMA): internal/delivery/testdata/xlink.xsd
	mkdir -p $(dir $@)
	curl -fsSL -o $@.download https://raw.githubusercontent.com/MPEGGroup/DASHSchema/$(DASH_SCHEMA_COMMIT)/DASH-MPD.xsd
	echo "$(DASH_SCHEMA_SHA256)  $@.download" | sha256sum -c -
	cp $< $(dir $@)
	sed 's|http://www.w3.org/XML/2008/06/xlink.xsd|xlink.xsd|' $@.download > $@
	rm $@.download

test: $(WEB_DEPS) $(DASH_SCHEMA)
	go test -race ./...
	go test ./internal/search -run Speed
	cd web && npm test -- --watch=false

$(GOLANGCI_LINT):
	GOBIN="$(CURDIR)/bin/tools" go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	mv bin/tools/golangci-lint $@

lint: gen-check $(GOLANGCI_LINT) $(WEB_DEPS) $(E2E_DEPS)
	$(BUF) lint
	$(BUF) format -d --exit-code
	go mod tidy -diff
	$(GOLANGCI_LINT) run ./...
	cd web && npm run lint
	cd web && npm run format:check
	cd e2e && npm run lint

check: lint test build

# The end-to-end tests run the built binary. They need ffmpeg, fpcalc and Google
# Chrome, or a Chromium with H.264 and AAC named by FRACTAL_E2E_BROWSER.
e2e: build $(E2E_DEPS)
	cd e2e && npm test

# 20,000 films and many streams; takes some minutes.
load: build $(E2E_DEPS)
	cd e2e && npm run load

# The Angular dev server on http://localhost:4200 proxies to the Go server on
# 127.0.0.1:8080. Restart to pick up Go changes.
dev: $(WEB_DEPS)
	go build -o bin/fractal-dev ./cmd/fractal
	@FRACTAL_LISTEN=127.0.0.1:8080 FRACTAL_DATA_DIR="$${FRACTAL_DATA_DIR:-$(CURDIR)/.data}" ./bin/fractal-dev serve -browse-roots / & pid=$$!; \
	trap 'kill $$pid 2>/dev/null; wait $$pid' EXIT; \
	trap 'exit 130' INT TERM; \
	cd web && npm start
