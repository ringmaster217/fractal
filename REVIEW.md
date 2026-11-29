# Review policy

Applies to human and agent reviews of every PR.

## Passes

1. **Correctness**: logic bugs, error handling, concurrency, resource leaks, and media correctness (segment alignment, MIME types, range requests).
2. **Security**: path traversal in `/media`, auth bypass, injection, secrets in the diff, unsafe handling of untrusted media files (the inputs to ffmpeg and similar tools).
3. **Contract**: API changes follow google.aip.dev, `make breaking` passes or the break is intentional and called out, generated code is committed and matches `proto/`.

## Severity

- **Important** means it must be fixed before merge: a bug the change introduces, a security issue, an unintended breaking change, or a departure from the accepted `spec.md` or `plan.md`.
- **Nit**: style or naming. Report at most **3** per review.

## Excluded

- Generated code: `server/gen/`, `api/openapi/`, `web/src/app/api/`, `buf.lock`, lockfiles
- Anything CI already enforces (gofmt, Prettier, buf lint, go vet)
