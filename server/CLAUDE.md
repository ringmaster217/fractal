# server/

Go module `github.com/ringmaster217/fractal/server`. Commands run from the repo root through `make`, or from here with plain `go test ./...`.

## Layout

- `cmd/fractal`: entry point (flags, signal handling, `http.Server`)
- `internal/server`: composes the routes `/api/`, `/media/` and `/`. Routing tests live here.
- `internal/gateway`: grpc-gateway mux and the public JSON encoding options (changing them breaks every client)
- `internal/api`: service implementations of the `gen/fractal/v1` interfaces
- `internal/media`: static serving of segments and manifests (range requests, MIME types, no directory listings)
- `internal/webui`: embedded SPA with an `index.html` fallback, plus a placeholder page when the UI isn't built
- `internal/library`, `internal/transcode`, `internal/packager`: not implemented yet. Read each `doc.go` before starting work in them.
- `gen/`: generated code. Do not edit.

## Conventions

- Use only the standard library `net/http` and `log/slog`. Ask before adding a router or logging dependency.
- Embed `fractalv1.Unimplemented*Server` in every service so adding an RPC doesn't break the build.
- Return gRPC `status` errors from services (`codes.NotFound`, etc.). The gateway maps them to HTTP status codes.
- Tests: prefer end-to-end tests through `server.New` and `httptest` over mocking the gateway. Use `t.Context()` and `t.TempDir()`.
- Keep `transcode` (encoding) and `packager` (manifest writing) separate. Manifest writers never re-encode media.
