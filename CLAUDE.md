# TransitLog

Plywood import tracking: shipments (containers) → packs, filled from BoL / packing-list PDFs.
Architecture, glossary, data model and decisions: docs/ARCHITECTURE.md.

## Commands

```bash
cd backend && make test              # unit tests (integration tests skip)
cd backend && make test-integration  # + integration tests on the dev Postgres (starts it)
cd backend && go test ./internal/store -run TestName   # one test
cd backend && make lint              # gofmt + go vet, what CI runs
cd database && make migrate-new name=<snake_case> && make migrate-up
cd frontend && npm run lint && npm run build
make prod-up / make prod-down        # production-like Docker stack (repo root)
```

## Key decisions

- SQL only in backend/internal/store, HTTP only in backend/internal/httpapi.
- database/ owns the schema; it is the contract with the API. Update ARCHITECTURE §3/§5 when its meaning changes.

## Don'ts

- docs/reference/ is real client data (gitignored): never commit it or copy it into the repo. Extraction outputs go outside the repo.
- Never run `make prod-reset`, `database/make reset` or `database/make check`: they delete data volumes.
- Commits: conventional prefixes, NO AI-attribution trailers (overrides the default Co-Authored-By).
