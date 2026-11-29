# Spec: Repository structure and API foundation

From: `intent.md` (2026-11-28)

## Decisions

### D1. Single monorepo
The proto definitions, server, web UI, Android client, and SDLC artifacts live in one repository.
- **Why:** schema, server, and clients change together, and one intent, spec and plan can span them. Embedding the UI needs the web build next to the server.
- **Consequences:** CI workflows filter by path, and releases use component-prefixed tags. A client may be split out later if it gets an independent team and release cadence.

### D2. Protobuf + grpc-gateway, with REST as the primary contract
Services are defined in `proto/fractal/v1`. Every RPC has a `google.api.http` annotation under `/api/v1/`. grpc-gateway runs **in-process** (`Register*HandlerServer`), and no gRPC listener is started.
- **Why:** one schema with typed server stubs, and a REST/JSON API that every platform can use.
- **Consequences:** gRPC interceptors don't run, so cross-cutting concerns go in HTTP middleware. A gRPC listener can be added later without changing services.

### D3. Public JSON encoding is fixed
lowerCamelCase field names, unpopulated fields emitted, `int64` values as strings, unknown request fields rejected. Defined in `server/internal/gateway`.
- **Why:** changing any of these breaks every client.

### D4. Clients consume a generated OpenAPI spec
`api/openapi/fractal_v1.swagger.yaml` is generated from proto and committed. The web client (`typescript-angular`) and native clients are generated from it. There are no per-language proto repos.

### D5. Generated code is committed and enforced
Go stubs, gateway, the OpenAPI spec, and the TypeScript client are committed and marked `linguist-generated`. CI runs `make check-generated`, and a Claude Code hook blocks hand edits.

### D6. Breaking-change detection on two levels
`buf breaking` with `WIRE_JSON` for messages and fields, and `oasdiff` against `main`'s OpenAPI spec for REST paths and verbs (which `buf breaking` doesn't check).

### D7. API style follows google.aip.dev
Resource-oriented design. Get/Create/Update return the resource, so buf's `RPC_RESPONSE_STANDARD_NAME` and `RPC_REQUEST_RESPONSE_UNIQUE` rules are disabled.

### D8. CMAF segments, DASH manifests
Media is pre-transcoded into CMAF (fMP4) and described by DASH `.mpd` manifests. Segment output must stay manifest-agnostic so other manifest formats can be added later **without re-transcoding**:
- one init segment plus separate media segment files per rendition
- keyframes aligned across renditions, with a fixed segment duration
- audio in separate (demuxed) tracks, one per language
- H.264 baseline rung, with HEVC and AV1 only as additional rungs, and AAC audio
- subtitles as sidecar WebVTT
Only DASH is produced, and no platform-specific clients or code are part of this project.

### D9. Single listener, single binary
`/api/*` for REST, `/media/*` for static segments and manifests (range requests, no listings), and `/` for the embedded SPA with an `index.html` fallback. The binary builds and runs without a UI build, serving a placeholder page.

### D10. Pinned tooling
Codegen plugins and oasdiff are pinned in `tools/go.mod` and run via `go tool`, so nothing has to be installed globally beyond Go, Node, buf, and Java.

## Acceptance criteria

- `make build` produces `bin/fractal`, and `GET /api/v1/system/info` returns JSON with `version` and `commit`
- `make test`, `make lint`, and `make check-generated` pass (the last one after the first commit)
- The UI is served at `/` and shows the server version through the generated client
- CI runs proto, server, and web checks on PRs, filtered by path
