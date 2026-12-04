# Fractal

Open-source media server that **pre-transcodes** media into CMAF segments and serves MPEG-DASH manifests. Nothing is transcoded at request time.

## Commands

- `make proto`: regenerate everything from `proto/` (Go stubs, gateway, OpenAPI spec, TypeScript client)
- `make build`: build the Angular UI, then the Go binary with the UI embedded (`bin/fractal`)
- `make test`: Go and Angular tests
- `make lint`: buf lint/format, gofmt, go vet
- `make breaking`: proto JSON-wire and OpenAPI breaking-change checks against `main`
- `make check-generated`: fail if generated code is stale
- Dev loop: `make run` in one terminal, `npm --prefix web start` in another (it proxies `/api` and `/media` to `:8096`)

## Architecture

- `proto/fractal/v1/`: the API's single source of truth. Every RPC has a `google.api.http` annotation, and all paths start with `/api/v1/`.
- `server/` (Go module `github.com/ringmaster217/fractal/server`): one listener serves `/api/*` (grpc-gateway, in-process), `/media/*` (static CMAF segments and manifests), and `/` (embedded Angular SPA). No gRPC listener is started.
- `web/`: Angular app. Its build output goes to `server/internal/webui/dist/web/` and is embedded with `go:embed`.
- `clients/android/`: Android phone and TV client. It consumes the REST API through `api/openapi/`.
- `tools/`: a separate Go module that pins the codegen plugins and oasdiff, run via `go -C tools tool <name>`.
- `intent/`: AI-native SDLC artifacts. Each change gets a folder holding `intent.md`, then `spec.md`, then `plan.md`. See `intent/README.md`.

## Conventions

- **REST/JSON is the client contract.** Clients use the OpenAPI spec, not protobuf libraries. Don't change the JSON encoding options in `server/internal/gateway`.
- **API design follows google.aip.dev** (resource-oriented). Use the `api-design` skill when touching `proto/`.
- **Changing the API:** follow the `proto-change` skill. Edit the proto, run `make proto`, `make lint` and `make breaking`, then commit the generated files in the same commit.
- **Media output stays manifest-agnostic.** Follow the CMAF rules in `server/internal/transcode/doc.go`. Only DASH manifests are produced today.
- **Nothing is implemented without an accepted `plan.md`** for non-trivial work. If implementation departs from the plan, update `plan.md` in the same commit.

## Things Claude gets wrong

- **Editing generated code.** `server/gen/`, `api/openapi/`, and `web/src/app/api/` are generated, and a hook blocks edits to them. Change `proto/` and run `make proto` instead.
- **gRPC interceptors.** They don't run, because the gateway uses `Register*HandlerServer`. Put auth, logging and similar concerns in HTTP middleware.
- **Platform-specific code.** Don't add HLS output or references to Apple platforms or clients. CMAF keeps that path open, but it's out of scope.

## Software factory

`/factory run` builds every open Linear issue labeled `factory` and
`repo › fractal` through intake → spec → build → gate → review → approve,
one PR per issue. State is in `.factory/jobs/` (gitignored); `factory-job` is
its only writer. Checks: `.factory/checks.sh`. Dashboard: `factory-dashboard`.

Each job works in its own git worktree at `.worktrees/<job-id>` (gitignored).
A tool run from the repo root that doesn't read `.gitignore` sees those copies
too; exclude `.worktrees/` in its config.

Fresh checkout: `npm --prefix web ci`, then `make build`. Validation commands are in `.factory/checks.sh`.
