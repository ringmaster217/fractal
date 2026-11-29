---
name: proto-change
description: Step-by-step workflow for changing the Fractal API (proto files, generated code, OpenAPI spec, clients). Use whenever editing anything under proto/.
---

# Changing the API

1. Load the `api-design` skill and follow its conventions.
2. Edit `proto/fractal/v1/*.proto`. New services also have to be registered in `server/internal/gateway/gateway.go` (add a field to `Services` and a `Register<Svc>HandlerServer` call) and wired up in `server/internal/server/server.go`.
3. Run `make proto`. This formats, lints, and regenerates `server/gen/`, `api/openapi/`, and `web/src/app/api/`. Never edit those by hand (a hook blocks it).
4. Run `make breaking`. If it reports a break:
   - If unintended, redesign (add the new thing and deprecate the old one).
   - If intended (pre-1.0, or explicitly agreed in `spec.md`), say so in the PR description.
5. Implement or adjust the service in `server/internal/api/`. Embed `Unimplemented<Svc>Server`.
6. Add a REST-level test in `server/internal/server/server_test.go` that exercises the HTTP path and checks the JSON.
7. Update consumers: the web UI uses the regenerated services in `web/src/app/api/`, and Android regenerates from the OpenAPI spec in its build.
8. Run `make lint test`, then commit the proto, generated files, and implementation **together**.
