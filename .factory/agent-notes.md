# Notes for the factory's agents

## All agents

- Fractal is an open-source media server that pre-transcodes media into CMAF segments and serves MPEG-DASH manifests. Nothing is transcoded at request time.
- Read CLAUDE.md, REVIEW.md and `intent/README.md`. Non-trivial work needs an accepted `plan.md` under `intent/NNNN-slug/`; update it in the same commit if the build departs from it.
- `server/gen/`, `api/openapi/` and `web/src/app/api/` are generated. Change `proto/` and run `make proto` (follow the `proto-change` and `api-design` skills), and commit the generated files in the same commit.
- Run the server with `./bin/fractal -addr :<port> -media-dir <dir>` (after `make build`) and the UI dev server with `npm --prefix web start` (its proxy targets :8096).

## intake

- Reject anything that adds HLS output or references Apple platforms or clients. Request-time transcoding never belongs here.

## reviewer-security

- Hot spots: path traversal in `/media`, auth or HTTP middleware (gRPC interceptors don't run), and untrusted media files passed to ffmpeg and similar tools.

## reviewer-ui

- The UI is the Angular app in `web/`. Flag any hand edits under `web/src/app/api/`.

## reviewer-ux

- Users run a self-hosted media server and watch on the web, Android phone or Android TV clients.

## approver

- A human must always see changes to `proto/` that break the REST/OpenAPI contract, to `server/internal/gateway` JSON encoding options, and to the CMAF rules in `server/internal/transcode/doc.go`.
