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
internal/domain                Shipment/Package/Attachment types, enums, validation (Normalize), the custom Date type
internal/store                 every SQL query: shipments and packages, list/search query builder, Postgres error translation
internal/httpapi               chi router + HTTP handlers (parse → validate → call store → encode); no SQL here
internal/storage               S3 client wrapper (upload, delete, presigned download URLs)
internal/testdb                integration-test helper: fresh, migrated schema per test package
```

## Running locally

Requires Go 1.26+ and Docker (for local Postgres). Document upload/download also needs S3: the easiest is the local one from `make prod-up` (repo root), with `S3_BUCKET=transitlog S3_ENDPOINT=http://localhost:8333 AWS_ACCESS_KEY_ID=localaccesskey AWS_SECRET_ACCESS_KEY=localsecretkey`.

```bash
cp .env.example .env          # edit if your local Postgres/S3 differ from the defaults
make db-up                    # delegates to ../database: start Postgres, apply migrations, load seed data
set -a && source .env && set +a
make run                      # go run ./cmd/api — listens on :8080 (expects the schema to already exist)
```

Production image: `docker build -t transitlog-api .` (distroless; `api healthcheck` backs the container health check). To run the whole stack like production, see `make prod-up` in ARCHITECTURE.md §6.1.

Other Makefile targets: `make build` (binary to `bin/api`), `make test` (unit only), `make test-integration` (unit + integration against the local Docker Postgres), `make lint` (gofmt + go vet), `make db-down`.

The server pings Postgres at startup and exits immediately if `DATABASE_URL` is wrong. It logs one JSON line per request (tagged with the request ID), and on SIGTERM/SIGINT it stops accepting connections and drains in-flight requests for up to 20s.

## Configuration

All config is env vars, loaded in `internal/config/config.go` — nothing is hardcoded. See `.env.example` for the full list:

| Var | Required | Purpose |
|---|---|---|
| `PORT` | no (default `8080`) | HTTP listen port |
| `DATABASE_URL` | **yes** | Postgres connection string, e.g. `postgres://user:pass@host:5432/db?sslmode=disable` |
| `AWS_REGION` | no (default `us-east-1`) | Region for the S3 client |
| `S3_BUCKET` | no* | Bucket for uploaded documents. If unset, the server starts with a warning, and document upload, download and delete answer 503 |
| `S3_ENDPOINT` | no | S3-compatible server for local production-like runs (e.g. `http://s3:8333`). Enables path-style URLs. Empty on AWS |
| `S3_PUBLIC_ENDPOINT` | no | Address browsers use for presigned URLs when it differs from `S3_ENDPOINT` (e.g. `http://localhost:8333`). Empty on AWS |
| `SESSION_SECRET` | no† | Reserved for the session-auth layer described in ARCHITECTURE.md §2 — not consumed by any code yet |

\* Required for documents. † Required once auth is implemented.

## Data model

Defined by [`../database/migrations/`](../database/migrations/) — see [`../database/README.md`](../database/README.md) for the ownership boundary and rules for schema changes. The API depends on these tables directly, so schema changes there can break queries here:

- **`shipments`** — one row per **container** (`container_number` unique). Several containers usually share one `bol_number`. See `internal/domain/shipment.go`; notable choices:
  - `status`: `ordered` / `in_transit` / `arrived_port` / `delivered`
  - `fulfillment_type` (`client_pickup` / `warehouse_storage`) + `warehouse_name`, required for warehouse storage, because the client runs three warehouses
  - `order_date`/`eta` are Postgres `date` columns, mapped to `domain.Date` (see [Gotcha: dates](#gotcha-dates-are-not-timetime))
  - `updated_at` is maintained by a DB trigger, not by the API
- **`packages`** — one row per **physical pack** in a container (`ON DELETE CASCADE`). `customer_po_number` set means the pack is sold; there is no separate flag. `pack_number` is optional and unique within its container. See `internal/domain/package.go`.
- Free-text search: `pg_trgm` GIN indexes on the container fields and on pack number + PO. `searchExpr` / `packageSearchExpr` (`internal/store/list.go`) must match them exactly; `TestSearchUsesTrigramIndex` fails if they drift
- **`documents`** — one row per uploaded PDF: metadata + S3 key, never file bytes. `sha256` unique (re-uploads are deduplicated). Linked to containers many-to-many through **`document_shipments`**
- **`users`** / **`sessions`** — created now so the schema doesn't need a breaking migration later, but nothing in `internal/httpapi` reads or writes them yet

## API reference

All request/response bodies are JSON. Dates are plain `"YYYY-MM-DD"` strings (not RFC3339 — see the gotcha below); timestamps (`created_at`/`updated_at`) are full RFC3339. `price` is an exact decimal returned as a JSON **string** (e.g. `"45000.1"`); requests may send a string or a number.

Request bodies are capped at 1 MB, and unknown fields are rejected with `400` so a typo like `bol_numbr` doesn't get silently dropped. The read-only `id`/`created_at`/`updated_at` fields are accepted and ignored, so you can PUT back an object you just fetched.

**Error codes:** `400` validation/bad params · `404` no such shipment, pack or document · `409` duplicate `container_number`, or a `pack_number` already used in that container, or packs already sold under a different PO · `412` stale `If-Match` · `428` missing `If-Match` on a pack `PUT` · `500` anything else (details are logged server-side, never returned).

### Shipments

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/shipments` | List, with sort/filter/search/pagination — see query params below |
| `GET` | `/api/shipments/export.csv` | Same query params as the list, returned as a CSV of **every** matching row (pagination ignored) |
| `POST` | `/api/shipments` | Create a container. `container_number` (uppercased, spaces removed) and `bol_number` required; `status` defaults to `ordered`, `fulfillment_type` to `client_pickup`, `price_currency` to `USD`; `warehouse_name` required for `warehouse_storage`. Optional `packages` array creates its packs in the same transaction (see [Packs](#packs)) |
| `PATCH` | `/api/shipments?bol_number=X` | Set `status` and/or `eta` on **every** container of that BoL. Body `{"status": "...", "eta": "YYYY-MM-DD" \| null}`, nothing else. Returns `{"updated": n}`; 404 if no container has that BoL |
| `GET` | `/api/shipments/{id}` | Fetch one (404 if missing). Returns an `ETag` header |
| `PUT` | `/api/shipments/{id}` | Full replace: omitted fields reset to defaults. Optional `If-Match: <ETag>` → `412` if someone else changed it first |
| `PATCH` | `/api/shipments/{id}` | Partial update: only the fields you send change (`null` clears a nullable field). Always concurrency-safe; `If-Match` optional |
| `DELETE` | `/api/shipments/{id}` | 204 on success, 404 if missing |

Create, PUT and PATCH all validate through the same `ShipmentInput.Normalize()`, so they accept exactly the same values. Responses include read-only `package_count` and `purchased_count`; PUT/PATCH accept and ignore them, but reject `packages`.

Shipment fields: `container_number`, `bol_number`, `mill`, `price`, `price_currency`, `destination`, `order_date`, `eta`, `status`, `fulfillment_type`, `warehouse_name`, `notes`, `gross_weight_kg`, `cbm`, plus read-only `id`, `package_count`, `purchased_count`, `created_at`, `updated_at`.

**List query params** (`GET /api/shipments`):

- `sort` — one of `container_number`, `bol_number`, `mill`, `price`, `destination`, `order_date`, `eta`, `status`, `created_at`, `updated_at` (default `eta`). Anything else → `400`. Rows with a null sort value always come last, and `id` breaks ties so pages never repeat or skip rows.
- `dir` — `asc` or `desc` (default `asc`); anything else → `400`
- `bol_number`, `status`, `fulfillment_type`, `mill`, `destination`, `warehouse_name` — equality filters, combinable (AND'd). Each accepts several values, OR'd together: `?status=ordered,in_transit` or `?status=ordered&status=in_transit`. `mill`/`destination`/`warehouse_name` are case-insensitive.
- `eta_from`, `eta_to`, `order_date_from`, `order_date_to` — inclusive `YYYY-MM-DD` date bounds
- `q` — free-text substring search (`ILIKE`, trigram-indexed) across container number, BoL number, mill, destination and notes, **or** any of the container's pack numbers and customer POs. `%` and `_` match literally.
- `page` (default 1), `page_size` (default 50, max 200); out-of-range values → `400`

Response:

```json
{ "items": [ /* shipments */ ], "total": 137, "page": 1, "page_size": 50 }
```

`total` counts all matches, not just this page.

**Security note:** `sort`/filter keys are matched against a fixed Go map (`sortableColumns`/`filterableColumns` in `internal/store/list.go`) before ever reaching SQL — this, not a query-builder library, is the actual injection defense (see ARCHITECTURE.md §2 for why). Values always go through pgx placeholders. Covered by `TestBuildListQueryUnknownSort` and the integration tests.

### Packs

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/shipments/{id}/packages` | Every pack in the container (404 if the container doesn't exist) |
| `POST` | `/api/shipments/{id}/packages` | Create packs. Body is a pack plus optional `count` (default 1, max 1000) to create that many identical packs; `pack_number` only allowed when `count` is 1. Returns 201 with the created packs |
| `GET` | `/api/packages/{id}` | One pack. Returns an `ETag` header |
| `PUT` | `/api/packages/{id}` | Full replace. **Requires** `If-Match: <ETag>` (`428` without it, `412` if the pack changed first), so an old copy can't erase a sale. Optional `shipment_id` moves the pack to another container. Read-only `id`/`purchased`/timestamps are accepted and ignored |
| `DELETE` | `/api/packages/{id}` | 204, or 404 |
| `POST` | `/api/packages/assign-po` | `{"package_ids": [...], "customer_po_number": "PO-123" \| null}` — sell (or, with `null`, un-sell) the listed packs in one transaction. The PO key is required. All-or-nothing: any unknown id → 404, and any pack already sold under a different PO → 409 with those ids in `package_ids`; nothing changes. To reassign on purpose, clear with `null` first. Returns `{"updated": n}` |

Pack fields: `pack_number`, `product`, `grade` (verbatim, e.g. `II/II (BB/BB)`), `surface`, `width_mm`, `length_mm`, `thickness_mm`, `quantity` (sheets, required, > 0), `volume_m3`, `weight_kg`, `customer_po_number`, plus read-only `id`, `shipment_id`, `purchased`, `created_at`, `updated_at`. Measurements must be > 0 when set.

A whole packing list in one request — the container and every pack are created together or not at all:

```json
POST /api/shipments
{
  "container_number": "XYZU3333330", "bol_number": "BOL0000003", "mill": "Example Mill A",
  "packages": [
    {"thickness_mm": 12, "width_mm": 1525, "length_mm": 1525, "quantity": 33, "count": 31},
    {"pack_number": "P0000001", "thickness_mm": 15, "quantity": 26, "weight_kg": 810}
  ]
}
```

The 201 response is the shipment plus a `packages` array of everything created. Validation errors name the line, e.g. `packages[1]: quantity ...`.

### Documents

Uploaded PDFs (packing lists, BoLs, waybills), stored in S3 and linked to containers. Extraction is not built yet ([INGESTION.md](../docs/INGESTION.md)).

| Method | Path | Notes |
|---|---|---|
| `POST` | `/api/documents` | `multipart/form-data`: one PDF in `file` (max 20 MB, checked by content, not extension), plus optional repeated `shipment_id` fields to link it. **201** with the new document; **200** with the existing one if the same file (SHA-256) was uploaded before, which also adds the new links. `413` too large, `415` not a PDF, `404` unknown `shipment_id` (nothing is stored) |
| `GET` | `/api/documents` | Newest first, `{items, total, page, page_size}`; `page`, `page_size` as for shipments |
| `GET` | `/api/shipments/{id}/documents` | Documents linked to the container (array; 404 if the container doesn't exist) |
| `GET` | `/api/documents/{id}` | One document |
| `GET` | `/api/documents/{id}/download` | **302** to a presigned S3 URL valid for 5 minutes; S3 serves the PDF inline under its original filename. Works as a plain link or `<iframe src>` |
| `PUT` | `/api/documents/{id}/shipments/{shipmentID}` | Link to a container. Idempotent, 204 |
| `DELETE` | `/api/documents/{id}/shipments/{shipmentID}` | Unlink, 204; 404 if they weren't linked |
| `DELETE` | `/api/documents/{id}` | Delete the document, its links and the stored file. 204 |

Document fields (all read-only): `id`, `original_filename`, `content_type` (`application/pdf`), `size_bytes`, `sha256`, `uploaded_at`, `shipment_ids` (oldest link first). Deleting a container keeps its documents and removes only the links. Upload, download and delete answer `503` when `S3_BUCKET` isn't set.

```bash
curl -F file=@"PL ABCU1234560.pdf" -F shipment_id=<container id> http://localhost:8080/api/documents
```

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

- **Auth** — `users`/`sessions` tables exist; no `/api/auth/login`, `/api/auth/logout`, or session-checking middleware yet. The API is currently fully open — do not deploy it anywhere reachable before this lands
- **Document ingestion** — designed in [`../docs/INGESTION.md`](../docs/INGESTION.md), not built

## Changes for the frontend

Migration 0003 changed the API. `frontend/src/App.tsx` needs these updates:

- **Removed fields** (now rejected with 400): `item_product`, `client_purchased`, `customer_po_number`, `total_containers`, `total_gross_weight_kg`, `total_cbm`.
- **New/renamed fields on shipments:** `container_number` (required), `gross_weight_kg`, `cbm`, and read-only `package_count`, `purchased_count`.
- **409** now means a duplicate `container_number`; `bol_number` repeats across containers.
- **Packs** have their own endpoints ([Packs](#packs)). Product, grade, size and customer PO live there. Sell packs with `POST /api/packages/assign-po`.
- **Filter one BoL** with `?bol_number=`, and update its status/ETA with `PATCH /api/shipments?bol_number=`.
- **Documents** (new): upload PDFs and show them on a container ([Documents](#documents)). Open one with a link to `/api/documents/{id}/download`.
- Unchanged gaps from before: read the list envelope's `items`, treat `price` as a string, sort/page on the server, send `If-Match` (required on a pack `PUT`).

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
curl -o shipments.csv "http://localhost:8080/api/shipments/export.csv?mill=example%20mill%20a"
curl "http://localhost:8080/api/shipments?bol_number=BOL0000001"
```

`make db-up` seeds two sample shipments (made-up values) to test against by hand.
