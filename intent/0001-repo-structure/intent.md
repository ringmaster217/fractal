# Intent: Repository structure and API foundation

Author: Ben Welker (with Claude)
Status: Specified

## Problem

Fractal will have a Go server, an embedded Angular UI, a protobuf-defined API, and several native clients. Without a deliberate structure, API changes would need coordinated releases across repos, generated code would drift from its schema, and the AI-assisted workflow would have no shared home for intent, specs, and plans.

## Proposed outcome

A single repository where one change can update the schema, server, web UI, and clients together. The API is defined once and every consumer is generated from it. CI catches stale generated code and breaking API changes. The AI-native SDLC artifacts have a defined place and process.

## Affected users and systems

- Maintainer and contributors: day-to-day workflow, build, CI
- Client developers, first- and third-party: consume the REST API through OpenAPI
- Future platform clients not maintained by this project

## Constraints

- Deployment stays simple: a single binary with the UI embedded
- Most clients use REST/JSON, and no planned first-party client needs native gRPC
- The media format must leave a path open to platforms this project won't maintain, without the codebase referencing them
- Open source: the workflow has to make sense to contributors who don't use Claude

## Open questions

- License choice (GPL-3.0 like Jellyfin, AGPL-3.0, Apache-2.0, or MIT)
- OpenAPI 2.0 (`protoc-gen-openapiv2`) or 3.x (`protoc-gen-openapi` from gnostic) long term
- Publish the proto module to the Buf Schema Registry for gRPC consumers?
- Add Google's `api-linter` to CI to enforce the API style guide (google.aip.dev)
- Container image and release pipeline (tag scheme `server/vX.Y.Z`, `android/vX.Y.Z`)
