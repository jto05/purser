# TransitLog Backend

Go API for the TransitLog shipments tracker. See [`../docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md) for the full system design/rationale — this doc covers just the backend: how to run it, its API surface, and what's built vs. still pending.

## Stack

| Layer | Choice |
|---|---|
| Router | [chi](https://github.com/go-chi/chi) v5 |
| Database | Postgres, accessed via [pgx](https://github.com/jackc/pgx) v5 (no ORM) |
| Schema & migrations | Owned separately in [`../database/`](../database/README.md) — the API does **not** run migrations |
| Object storage | AWS S3 via `aws-sdk-go-v2` (PDFs — never stored in Postgres) |
| Auth | Not yet implemented — schema exists, handlers don't (see [Known gaps](#known-gaps-vs-architecturemd)) |

## Project layout

```
cmd/api/main.go              entrypoint: loads config, wires dependencies, starts the HTTP server
internal/config               env var loading (internal/config/config.go)
internal/domain                Shipment/Attachment structs, Status/FulfillmentType enums, the custom Date type
internal/httpapi               chi router + all HTTP handlers
internal/storage               S3 client wrapper (upload, delete, presigned download URLs)
```

## Running locally

Requires Go 1.26+, Docker (for local Postgres), and — only if you touch attachments — valid AWS credentials in your environment (`aws configure` or exported `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`).

```bash
cp .env.example .env          # edit if your local Postgres/S3 differ from the defaults
make db-up                    # delegates to ../database: start Postgres, apply migrations, load seed data
set -a && source .env && set +a
make run                      # go run ./cmd/api — listens on :8080 (expects the schema to already exist)
```

Other Makefile targets: `make build` (binary to `bin/api`), `make test`, `make db-down`.

`GET /healthz` returns `200 ok` once the DB connection is confirmed live — use it to check the server actually started.

## Configuration

All config is env vars, loaded in `internal/config/config.go` — nothing is hardcoded. See `.env.example` for the full list:

| Var | Required | Purpose |
|---|---|---|
| `PORT` | no (default `8080`) | HTTP listen port |
| `DATABASE_URL` | **yes** | Postgres connection string, e.g. `postgres://user:pass@host:5432/db?sslmode=disable` |
| `AWS_REGION` | no (default `us-east-1`) | Region for the S3 client |
| `S3_BUCKET` | no* | Bucket for shipment attachments. If unset, the server still starts but logs a warning — attachment endpoints will fail once they exist |
| `SESSION_SECRET` | no† | Reserved for the session-auth layer described in ARCHITECTURE.md §2 — not consumed by any code yet |

\* Required once attachment upload/download is implemented. † Required once auth is implemented.

## Data model

Defined by [`../database/migrations/`](../database/migrations/) — see [`../database/README.md`](../database/README.md) for the ownership boundary and rules for schema changes. The API depends on these tables directly, so schema changes there can break queries here:

- **`shipments`** — one row per Bill of Lading. See `internal/domain/shipment.go` for the full field list; notable choices:
  - `status`: `ordered` / `in_transit` / `arrived_port` / `delivered` (richer than the SRS's binary flag — see ARCHITECTURE.md §1)
  - `fulfillment_type` (`client_pickup` / `warehouse_storage`) + `warehouse_name`: split out after the client confirmed they run **three separate warehouses**, so a single boolean couldn't say which one
  - `order_date`/`eta` are Postgres `date` columns, mapped to a custom `domain.Date` type (see [Gotcha: dates](#gotcha-dates-are-not-timetime) below) — not `time.Time`
  - a `pg_trgm` GIN index over `item_product || notes || customer_po_number` backs the free-text search on the list endpoint
- **`attachments`** — 1:N on shipments; stores only the S3 key + metadata, never file bytes
- **`users`** / **`sessions`** — created now so the schema doesn't need a breaking migration later, but nothing in `internal/httpapi` reads or writes them yet

## API reference

All request/response bodies are JSON. Dates are plain `"YYYY-MM-DD"` strings (not RFC3339 — see the gotcha below); timestamps (`created_at`/`updated_at`) are full RFC3339.

### Shipments

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/shipments` | List, with sort/filter/search/pagination — see query params below |
| `POST` | `/api/shipments` | Create. `bol_number` required; `status` defaults to `ordered`, `fulfillment_type` defaults to `client_pickup`, `price_currency` defaults to `USD` |
| `GET` | `/api/shipments/{id}` | Fetch one (404 if missing) |
| `PUT` | `/api/shipments/{id}` | Full replace — send the complete object, not a partial patch |
| `DELETE` | `/api/shipments/{id}` | 204 on success, 404 if missing |

**List query params** (`GET /api/shipments`):

- `sort` — one of `bol_number`, `item_product`, `mill`, `price`, `destination`, `order_date`, `eta`, `status`, `created_at` (default `eta`). Anything else → `400`.
- `dir` — `asc` or `desc` (default `asc`)
- `status`, `mill`, `destination`, `fulfillment_type`, `warehouse_name` — exact-match filters, combinable
- `q` — free-text search (`ILIKE`) across `item_product`, `notes`, `customer_po_number`
- `page` (default 1), `page_size` (default 50, max 200)

**Security note:** `sort`/filter keys are matched against a fixed Go map (`sortableColumns`/`filterableColumns` in `internal/httpapi/shipments.go`) before ever reaching SQL — this, not a query-builder library, is the actual injection defense (see ARCHITECTURE.md §2 for why). Values always go through pgx placeholders. Verified manually: `?sort=price;%20DROP%20TABLE%20shipments;--` → `400 unknown sort field`, table untouched.

### Meta (typeahead endpoints)

| Method | Path |
|---|---|
| `GET` | `/api/meta/mills` |
| `GET` | `/api/meta/destinations` |
| `GET` | `/api/meta/warehouses` |

Each returns a JSON array of distinct non-empty values currently in `shipments` for that column (max 100, alphabetical) — backs frontend filter dropdowns/typeaheads without hard-enforcing a lookup table.

### Health

`GET /healthz` → `200 ok` if the DB is reachable, `503` otherwise.

## Gotcha: dates are not `time.Time`

`order_date` and `eta` are `domain.Date`, not `*time.Time`. This exists because Go's default JSON handling for `time.Time` requires full RFC3339 (`"2026-01-15T00:00:00Z"`) and rejects a bare `"2026-01-15"` — which is what any date picker or curl-by-hand will naturally send. `domain.Date` (`internal/domain/date.go`) accepts/emits plain `YYYY-MM-DD`, is nullable (`Valid bool`, marshals to `null`), and implements `sql.Scanner`/`driver.Valuer` so it round-trips through pgx transparently. If you add another date-only field, use `domain.Date`, not `time.Time`.

## Known gaps vs. ARCHITECTURE.md

This scaffold covers shipments CRUD + list/search only. Not yet built (see ARCHITECTURE.md §2/§7 Phase 1 for the full intended scope):

- **Attachment endpoints** — `internal/storage/s3.go` has a working upload/delete/presigned-download wrapper, but no HTTP handlers wire it to `/api/shipments/{id}/attachments` yet
- **Auth** — `users`/`sessions` tables exist; no `/api/auth/login`, `/api/auth/logout`, or session-checking middleware yet. The API is currently fully open — do not deploy it anywhere reachable before this lands
- **`containers` child table** — deliberately deferred per ARCHITECTURE.md (client wasn't sure it's needed day-to-day)

## Testing this by hand

No automated tests yet (`make test` runs `go test ./...`, currently a no-op). To sanity-check manually:

```bash
make db-up
set -a && source .env && set +a
make run &

curl http://localhost:8080/healthz

curl -X POST http://localhost:8080/api/shipments -H "Content-Type: application/json" -d '{
  "bol_number": "TEST-001", "item_product": "Birch Plywood", "mill": "Test Mill",
  "destination": "Los Angeles, CA", "order_date": "2026-01-15", "eta": "2026-02-10",
  "status": "in_transit", "fulfillment_type": "warehouse_storage", "warehouse_name": "Warehouse A"
}'

curl "http://localhost:8080/api/shipments?sort=eta&dir=asc&status=in_transit&q=Birch"
```

The two real sample BoLs in [`../docs/reference/`](../docs/reference/) (`BOL00000010900.pdf`, `BOL0000002.pdf`) are the canonical manual test fixtures — enter their data and confirm sort/filter/search behave as expected before considering a change done.
