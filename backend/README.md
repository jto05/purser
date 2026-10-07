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
internal/domain                Shipment/ShipmentInput/Attachment structs, enums, validation (Normalize), the custom Date type
internal/store                 every SQL query: shipments repository, list/search query builder, Postgres error translation
internal/httpapi               chi router + HTTP handlers (parse → validate → call store → encode); no SQL here
internal/storage               S3 client wrapper (upload, delete, presigned download URLs)
internal/testdb                integration-test helper: fresh, migrated schema per test package
```

## Running locally

Requires Go 1.26+, Docker (for local Postgres), and — only if you touch attachments — valid AWS credentials in your environment (`aws configure` or exported `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`).

```bash
cp .env.example .env          # edit if your local Postgres/S3 differ from the defaults
make db-up                    # delegates to ../database: start Postgres, apply migrations, load seed data
set -a && source .env && set +a
make run                      # go run ./cmd/api — listens on :8080 (expects the schema to already exist)
```

Other Makefile targets: `make build` (binary to `bin/api`), `make test` (unit only), `make test-integration` (unit + integration against the local Docker Postgres), `make lint` (gofmt + go vet), `make db-down`.

The server pings Postgres at startup and exits immediately if `DATABASE_URL` is wrong. It logs one JSON line per request (tagged with the request ID), and on SIGTERM/SIGINT it stops accepting connections and drains in-flight requests for up to 20s.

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
  - a `pg_trgm` GIN index over `bol_number`, `item_product`, `mill`, `destination`, `notes` and `customer_po_number` backs the free-text search. The backend's `searchExpr` (`internal/store/list.go`) must match the index expression exactly, and `TestSearchUsesTrigramIndex` fails if they drift
  - `updated_at` is maintained by a DB trigger, not by the API
  - a CHECK requires `warehouse_name` whenever `fulfillment_type = warehouse_storage`
- **`attachments`** — 1:N on shipments; stores only the S3 key + metadata, never file bytes
- **`users`** / **`sessions`** — created now so the schema doesn't need a breaking migration later, but nothing in `internal/httpapi` reads or writes them yet

## API reference

All request/response bodies are JSON. Dates are plain `"YYYY-MM-DD"` strings (not RFC3339 — see the gotcha below); timestamps (`created_at`/`updated_at`) are full RFC3339. `price` is an exact decimal returned as a JSON **string** (e.g. `"45000.1"`); requests may send a string or a number.

Request bodies are capped at 1 MB, and unknown fields are rejected with `400` so a typo like `bol_numbr` doesn't get silently dropped. The read-only `id`/`created_at`/`updated_at` fields are accepted and ignored, so you can PUT back an object you just fetched.

**Error codes:** `400` validation/bad params · `404` no such shipment · `409` duplicate `bol_number` · `412` stale `If-Match` · `500` anything else (details are logged server-side, never returned).

### Shipments

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/shipments` | List, with sort/filter/search/pagination — see query params below |
| `GET` | `/api/shipments/export.csv` | Same query params as the list, returned as a CSV of **every** matching row (pagination ignored) |
| `POST` | `/api/shipments` | Create. `bol_number` required; `status` defaults to `ordered`, `fulfillment_type` defaults to `client_pickup`, `price_currency` defaults to `USD`; `warehouse_name` required for `warehouse_storage` |
| `GET` | `/api/shipments/{id}` | Fetch one (404 if missing). Returns an `ETag` header |
| `PUT` | `/api/shipments/{id}` | Full replace: omitted fields reset to defaults. Optional `If-Match: <ETag>` → `412` if someone else changed it first |
| `PATCH` | `/api/shipments/{id}` | Partial update: only the fields you send change (`null` clears a nullable field). Always concurrency-safe; `If-Match` optional |
| `DELETE` | `/api/shipments/{id}` | 204 on success, 404 if missing |

Create, PUT and PATCH all validate through the same `ShipmentInput.Normalize()`, so they accept exactly the same values.

**List query params** (`GET /api/shipments`):

- `sort` — one of `bol_number`, `item_product`, `mill`, `price`, `destination`, `order_date`, `eta`, `status`, `created_at`, `updated_at` (default `eta`). Anything else → `400`. Rows with a null sort value always come last, and `id` breaks ties so pages never repeat or skip rows.
- `dir` — `asc` or `desc` (default `asc`); anything else → `400`
- `status`, `fulfillment_type`, `mill`, `destination`, `warehouse_name` — equality filters, combinable (AND'd). Each accepts several values, OR'd together: `?status=ordered,in_transit` or `?status=ordered&status=in_transit`. `mill`/`destination`/`warehouse_name` are case-insensitive.
- `eta_from`, `eta_to`, `order_date_from`, `order_date_to` — inclusive `YYYY-MM-DD` date bounds
- `q` — free-text substring search (`ILIKE`, trigram-indexed) across BoL number, product, mill, destination, notes and customer PO. `%` and `_` match literally.
- `page` (default 1), `page_size` (default 50, max 200); out-of-range values → `400`

Response:

```json
{ "items": [ /* shipments */ ], "total": 137, "page": 1, "page_size": 50 }
```

`total` counts all matches, not just this page.

**Security note:** `sort`/filter keys are matched against a fixed Go map (`sortableColumns`/`filterableColumns` in `internal/httpapi/shipments.go`) before ever reaching SQL — this, not a query-builder library, is the actual injection defense (see ARCHITECTURE.md §2 for why). Values always go through pgx placeholders. Covered by `TestBuildListQueryUnknownSort` and the integration tests.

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

This covers shipments CRUD, list/search and CSV export. Not yet built (see ARCHITECTURE.md §2/§7 Phase 1 for the full intended scope):

- **Attachment endpoints** — `internal/storage/s3.go` has a working upload/delete/presigned-download wrapper, but no HTTP handlers wire it to `/api/shipments/{id}/attachments` yet
- **Auth** — `users`/`sessions` tables exist; no `/api/auth/login`, `/api/auth/logout`, or session-checking middleware yet. The API is currently fully open — do not deploy it anywhere reachable before this lands
- **`containers` child table** — deliberately deferred per ARCHITECTURE.md (client wasn't sure it's needed day-to-day)

## Testing

```bash
make test               # unit tests (query builder, validation, Date JSON) — no DB needed
make test-integration   # + end-to-end HTTP tests against the local Docker Postgres
```

Integration tests run when `TEST_DATABASE_URL` is set (and skip otherwise). Each test package applies every `../database/migrations/*.up.sql` into its own throwaway schema, so pointing them at your dev database never touches its data. CI (`.github/workflows/backend.yml`) runs `make lint` plus the full suite against a Postgres service container.

To poke at it by hand:

```bash
make db-up
set -a && source .env && set +a
make run &

curl http://localhost:8080/healthz
curl "http://localhost:8080/api/shipments?sort=eta&status=in_transit,ordered&q=birch"
curl -o shipments.csv "http://localhost:8080/api/shipments/export.csv?mill=Example Mill A"
```

The two real sample BoLs in [`../docs/reference/`](../docs/reference/) (`BOL00000010900.pdf`, `BOL0000002.pdf`) are the canonical manual test fixtures — `make db-up` seeds both.
