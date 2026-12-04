# Single entry point for building, testing and generating code.
# Run `make help` for a list of targets.

VERSION ?= dev
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null)
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT)

OPENAPI_SPEC := api/openapi/fractal_v1.swagger.yaml
BASE_REF     ?= main
GENERATED    := server/gen api/openapi web/src/app/api

.DEFAULT_GOAL := help
.PHONY: help proto web server build run test test-server test-web lint breaking check-generated clean

help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

proto: ## Regenerate Go stubs, gateway, OpenAPI spec and the TypeScript client
	buf format -w
	buf lint
	rm -rf server/gen api/openapi
	buf generate
	npm --prefix web run gen:api

web: ## Build the Angular UI into server/internal/webui/dist
	npm --prefix web run build

server: ## Build the server binary (embeds whatever web build exists)
	cd server && CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o ../bin/fractal ./cmd/fractal

build: web server ## Build the UI and the server binary

run: build ## Build and run the server on :8096
	./bin/fractal

test: test-server test-web ## Run all tests

test-server:
	cd server && go test ./...

test-web:
	npm --prefix web test -- --watch=false

lint: ## Lint proto and Go code
	buf lint
	buf format -d --exit-code
	cd server && test -z "$$(gofmt -l cmd internal)" || (gofmt -l cmd internal; exit 1)
	cd server && go vet ./...

breaking: ## Check proto (JSON wire) and REST (OpenAPI) breaking changes against $(BASE_REF)
	buf breaking --against '.git#ref=$(BASE_REF)'
	@mkdir -p bin && if git show $(BASE_REF):$(OPENAPI_SPEC) > bin/openapi-base.yaml 2>/dev/null; then \
		go -C tools tool oasdiff breaking $(CURDIR)/bin/openapi-base.yaml $(CURDIR)/$(OPENAPI_SPEC) --fail-on ERR; \
	else echo "no $(OPENAPI_SPEC) on $(BASE_REF); skipping OpenAPI diff"; fi

check-generated: proto ## Fail if generated code is out of date with proto/
	@git add -N $(GENERATED) 2>/dev/null; \
	git diff --exit-code --stat -- $(GENERATED) || \
		(echo "Generated code is stale. Run 'make proto' and commit the result." && exit 1)

clean: ## Remove build outputs
	rm -rf bin server/internal/webui/dist/web
