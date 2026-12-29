---
paths:
  - "backend/internal/httpapi/**"
  - "backend/internal/store/**"
  - "backend/internal/ingest/**"
---

# Error Handling (Go)

- The store returns sentinel errors (`store.ErrNotFound`, ...) and translates Postgres constraint violations in `store/errors.go`; check them with `errors.Is`/`errors.As`, never by string.
- Wrap with context: `fmt.Errorf("load shipment %s: %w", id, err)`. Never discard an error with `_ =` unless the comment says why.
- Handlers send errors through `writeError` / `writeStoreError` (`{"error": msg}`): 400 validation, 404 not found, 409 conflict, 503 when S3 isn't configured, 500 otherwise.
- Unexpected errors are logged with the request ID and returned as a generic 500. Never put raw DB errors or internal paths in a response.
- Retry transient network errors (S3, Anthropic API) with backoff; never retry validation errors.
