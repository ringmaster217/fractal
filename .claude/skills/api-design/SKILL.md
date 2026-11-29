---
name: api-design
description: Fractal API design conventions for proto/ (google.aip.dev resource-oriented design, google.api.http annotations, JSON encoding). Use whenever adding or changing services, RPCs, messages, or fields in proto/.
---

# Fractal API design

The proto files are the source of truth, but **clients use the REST/JSON API** through the generated OpenAPI spec. Design for how the JSON and the URLs look.

## Resources and methods (google.aip.dev)

- Model nouns as resources with a `name` field: `libraries/{library}/items/{item}`.
- Standard methods and their HTTP mapping:
  - `Get<R>`: `get: "/api/v1/{name=libraries/*/items/*}"`, returns `R`
  - `List<R>s`: `get: "/api/v1/{parent=libraries/*}/items"`, with `page_size`, `page_token`, `next_page_token`
  - `Create<R>`: `post: "/api/v1/{parent=libraries/*}/items" body: "item"`, returns `R`
  - `Update<R>`: `patch: "/api/v1/{item.name=libraries/*/items/*}" body: "item"`, with a `google.protobuf.FieldMask update_mask`
  - `Delete<R>`: `delete: "/api/v1/{name=libraries/*/items/*}"`, returns `google.protobuf.Empty`
- Custom methods: `post: "/api/v1/{name=libraries/*}:scan" body: "*"`.
- Every HTTP path starts with `/api/v1/`.
- Annotate fields with `google.api.field_behavior` (`REQUIRED`, `OUTPUT_ONLY`, `IMMUTABLE`).
- Long-running work such as scans and transcodes should return a job resource the client can poll. Don't use streaming RPCs, because the gateway streams NDJSON, which browsers handle poorly.

## JSON surface

- Field names become lowerCamelCase in JSON. Name proto fields in snake_case as usual.
- `int64`/`uint64` serialize as **strings**. Use `int32` where the range allows, and `google.protobuf.Duration` or `Timestamp` for time.
- Avoid `oneof`, `google.protobuf.Any`, and `Struct` in client-facing messages. OpenAPI 2.0 represents them poorly, so generated clients get weak types.
- Enums: the first value is `<ENUM>_UNSPECIFIED = 0`, and values are prefixed with the enum name.

## Compatibility

- Never rename or renumber fields, rename enum values, or change HTTP paths or verbs of released RPCs. `make breaking` checks both proto (`WIRE_JSON`) and REST (oasdiff).
- To replace something, add the new field or RPC and mark the old one `deprecated = true`.

## Not in the API

- Media manifests and segments are served under `/media/` as static files and are never proto RPCs.
