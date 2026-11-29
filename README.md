# Fractal

A self-hosted media server that **transcodes ahead of time** instead of on the fly. Your library is encoded once into CMAF segments and served as MPEG-DASH, so playback is just static file serving: cheap, cacheable, and identical on every client.

> Status: early scaffolding. Nothing is transcoded yet.

## Repository layout

| Path | What |
| --- | --- |
| `proto/` | API definition (protobuf with `google.api.http` REST annotations) |
| `api/openapi/` | Generated OpenAPI spec, the REST contract for clients |
| `server/` | Go server: REST API, media serving, embedded web UI |
| `web/` | Angular web UI |
| `clients/android/` | Android phone and TV client |
| `intent/` | Design history: intent, then spec, then plan for each change |
| `tools/` | Pinned code-generation tooling |

## Building

Requirements: Go, Node.js, [buf](https://buf.build/docs/installation), and Java (for the OpenAPI client generator).

```sh
npm --prefix web ci
make build      # bin/fractal with the web UI embedded
make run        # serves on http://localhost:8096
make help       # all targets
```

## Contributing

Larger changes start as an `intent.md` (see [`intent/README.md`](intent/README.md)). Open an issue or discussion first, and once it's accepted it becomes an intent.
