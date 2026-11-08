# TransitLog Architecture

TransitLog tracks plywood an importer has in transit: what's on the water, when it lands, and which of it is sold. This doc explains how the parts fit together and the rules that hold them together. Details live in the component docs:

- [`backend/README.md`](../backend/README.md) — running the API, config, endpoint reference
- [`database/README.md`](../database/README.md) — migration commands, schema-change rules
- [`frontend/README.md`](../frontend/README.md) — running the UI

**Built vs planned.** The code today stores one row per bill of lading (BoL). The agreed next step is one row per **container** with one row per **pack** inside it (§3.2), followed by PDF ingestion (§7). Anything marked *planned* is design only.

## Glossary

| Term | Meaning |
|---|---|
| BoL | The carrier/forwarder document for one ocean booking. Usually covers several containers |
| Container | One shipping container, ISO 6346 number (4 letters + 7 digits, the last digit a check digit) |
| Pack | One strapped bundle of identical plywood sheets (~1 m³). A container holds 30–40 |
| Packing list | The mill's list of a container's packs. Either one row per pack, or grouped lines ("40 packs × 33 sheets") |
| Customer PO | The PO of the client's own customer, entered by a person when packs are sold |

## 1. System

```mermaid
flowchart LR
    spa["frontend/<br/>Vite + React"] -- "JSON /api/*" --> api["backend/<br/>Go API (chi)"]
    api -- "pgx" --> pg[("Postgres 16<br/>schema: database/")]
    api -- "SDK" --> s3[("S3<br/>PDFs")]
    api -. "planned: ingest worker" .-> ext[["extractor"]]
```

- **Three parts, two contracts.** The Postgres schema is the database ↔ backend contract (no ORM, so column names are public). The JSON API is the backend ↔ frontend contract. See §5.
- **Stateless API.** All state is in Postgres and S3, so any instance can be replaced.
- **Migrations run outside the API**, via the `migrate` CLI: `make db-up` locally, or a deploy step before a new version starts.
- In dev, Vite proxies `/api` to `:8080`, so there's no CORS. Production serves the SPA and the API from one origin too.

## 2. Repository layout

```
backend/
  cmd/api/            entry point: config → DB pool (ping) → optional S3 → server → graceful shutdown
  internal/domain/    types + validation; imports nothing internal
  internal/store/     all SQL; translates Postgres errors to domain errors
  internal/httpapi/   router, middleware, handlers, JSON/CSV encoding
  internal/storage/   S3 upload/delete/presign
  internal/config/    env vars
  internal/testdb/    per-test isolated, migrated schema
database/             migrations/, seed/, docker-compose.yml, Makefile
frontend/             src/App.tsx
docs/reference/       sample documents: local only, never committed (real client data)
```

## 3. Data model

| Migration | State | Contents |
|---|---|---|
| `0001_init` | built | `shipments`, `attachments`, `users`, `sessions`; `pg_trgm`, `pgcrypto` |
| `0002_search_and_integrity` | built | search index, warehouse-name CHECK, `updated_at` trigger |
| `0003_containers_packages` | planned | §3.2 |
| `0004_documents` | planned | §7 |

### 3.1 Today

`shipments` has one row per BoL, with a unique `bol_number`. Notable columns:
- `price` is `numeric(12,2)`: exact, and sent as a JSON string.
- `order_date` / `eta` are `date`, not timestamps.
- `status` CHECK: `ordered | in_transit | arrived_port | delivered`.
- `fulfillment_type` CHECK: `client_pickup | warehouse_storage`. `warehouse_name` is required for `warehouse_storage`, because the client has three warehouses.
- `updated_at` is maintained by a trigger and never set by the API.

The other tables:
- `attachments`: S3 key and metadata, cascades with its shipment. No endpoints yet.
- `users` / `sessions`: for the planned login. Not used yet.

Full columns are in `database/migrations/`.

### 3.2 Planned: containers and packs

The client works from packing lists and sells packs out of containers, so:

```mermaid
erDiagram
    shipments ||--o{ packages : contains
    shipments {
        text container_number UK
        text bol_number "indexed, not unique"
        text mill
        text status
        date eta
        date order_date
    }
    packages {
        uuid shipment_id FK "ON DELETE CASCADE"
        text pack_number "nullable, unique per container"
        text product
        text grade "verbatim"
        numeric width_mm
        numeric length_mm
        numeric thickness_mm
        int quantity "sheets, > 0"
        numeric volume_m3
        numeric weight_kg
        text customer_po_number "NULL = available"
    }
```

`shipments` changes:
- Add `container_number`. Existing rows are backfilled `'UNKNOWN-' || id`.
- Drop the `bol_number` unique constraint.
- Move `item_product` and `customer_po_number` to `packages`.
- Drop `client_purchased` and `total_containers`, which become derived values.
- Rename `total_gross_weight_kg` → `gross_weight_kg` and `total_cbm` → `cbm`.

Rules:
1. **One `packages` row per physical pack.** Grouped input ("40 packs") is expanded into 40 rows, so selling 10 means tagging 10 rows rather than splitting one.
2. **Purchased ⇔ `customer_po_number IS NOT NULL`.** There is no boolean.
3. **Only people set customer POs.** Ingestion never writes them.

Planned API:
- `POST /api/shipments` accepts `packages[]`, inserted in one transaction.
- `GET` / `POST /api/shipments/{id}/packages`. POST takes an optional `count`.
- `PUT` / `DELETE /api/packages/{id}`.
- `POST /api/packages/assign-po`.
- `PATCH /api/shipments?bol_number=` updates status and ETA for a whole BoL.

This breaks the frontend and the §5 contracts, so ship it in one PR with the backend changes.

## 4. Backend

**Dependency rule:** `cmd/api → httpapi → store → pgx`. Everything may import `domain`, and `domain` imports nothing internal. `httpapi` never contains SQL; `store` never knows about HTTP.

**Middleware**, in order:
1. `RequestID`
2. a JSON request logger
3. `Recoverer`
4. `Timeout(30s)`, which also cancels in-flight queries

**Handler pattern:** parse → `Normalize()` → store call → `writeJSON`, or `writeStoreError` on failure. `Normalize()` is the only validation path; create, PUT and PATCH all use it. `decodeJSON` caps the body at 1 MB and rejects unknown fields and trailing data.

**Error → status**, mapped in one place (`writeStoreError`):

| Error | HTTP |
|---|---|
| `domain.ValidationError` (incl. CHECK/NOT NULL via `translate`) | 400 |
| `store.ErrNotFound` | 404 |
| `store.ErrDuplicateBOL` (→ `ErrDuplicateContainer` after §3.2) | 409 |
| `store.ErrStale` (stale `If-Match`) | 412 |
| anything else | 500, logged with the request ID; the client sees a generic message |

**SQL safety.** Values only ever go in as `$n` parameters. Sort and filter columns come from the allowlists in `store/list.go`, so an unknown key is a 400. `escapeLike` makes `%` and `_` match literally. Ordering is `<col> <dir> NULLS LAST, id` so pages stay stable.

**Search index contract.** `store.searchExpr` must be textually identical to the `idx_shipments_search` expression, or Postgres won't use the index. `TestSearchUsesTrigramIndex` enforces this. Changing the searchable fields therefore needs a migration *and* a code change.

**Optimistic concurrency.** The ETag is `updated_at` in Unix microseconds. PUT and PATCH honor `If-Match`, and PATCH also guards its own read-modify-write. This relies on the `updated_at` trigger.

**CSV export** (`/api/shipments/export.csv`) takes the list filters, ignores paging, and streams rows through `store.Each`.

**Shutdown:** on SIGTERM the server drains in-flight requests for 20 s.

Routes and payloads: [`backend/README.md`](../backend/README.md#api-reference).

## 5. Contracts — change both sides together

| If you change… | …also change |
|---|---|
| a `shipments` column | `shipmentColumns`, `scanShipment`, `inputArgs` (`store/shipments.go`); `domain.ShipmentInput`; `exportHeader`/`csvRow` (`httpapi/export.go`) |
| `status` / `fulfillment_type` values | the constants and `Valid()` in `domain/shipment.go` |
| `idx_shipments_search` | `searchExpr` (`store/list.go`) |
| the unique-constraint name | `translate` (`store/errors.go`) |
| the `updated_at` trigger | don't: ETags depend on it |
| a sortable/filterable column | the allowlists in `store/list.go` |

**JSON contract for the frontend:**
- The list returns `{items, total, page, page_size}`.
- `price` is a decimal string.
- Dates are `"YYYY-MM-DD"` or `null`.
- Errors are `{"error": msg}`.
- Send the `ETag` back as `If-Match`.
- Sort, filter and page on the server.

`frontend/src/App.tsx` predates this contract: it reads a bare array, sorts on the client, treats `price` as a number, and sends no `If-Match`.

## 6. Running and testing

```bash
cd backend && make db-up                                  # Postgres in Docker + migrate + seed
cp .env.example .env && set -a && source .env && set +a   # only DATABASE_URL is required
make run                                                  # API on :8080
cd ../frontend && npm install && npm run dev              # UI on :5173
```

| Command | Runs |
|---|---|
| `make lint` (backend) | gofmt + go vet |
| `make test` | unit tests |
| `make test-integration` | everything, against local Postgres. Each package uses its own schema |
| `make check` (database) | migration round trip: up → down all → up → seed |

CI:
- `backend.yml` runs lint and all tests against Postgres 16.
- `database.yml` runs `make check`.

## 7. Planned: document ingestion

Goal: upload a packing list, BoL or waybill in any layout or language, get back the proposed container and pack rows, and have a person approve them. Some PDFs have no text layer, so there is no per-format parsing code.

```mermaid
stateDiagram-v2
    [*] --> uploaded: POST /api/documents (sha256-deduped, PDF to S3)
    uploaded --> extracting: worker claims job (FOR UPDATE SKIP LOCKED)
    extracting --> needs_review: extracted + validated
    extracting --> failed
    failed --> uploaded: retry
    needs_review --> applied: person reviews, edits, applies (one transaction)
```

Full client workflow and design: [`INGESTION.md`](INGESTION.md).

1. **Extract** with **Claude Opus 5.5**, which reads the PDF directly, behind an `extract` interface. A one-day spike on the sample documents confirms accuracy and cost before the pipeline is built.
   - The output is JSON: doc type, BoL, containers, pack *lines* and printed totals, with a source snippet for each value.
   - Lines become one pack row each on apply (§3.2 rule 1).
2. **Validate in Go.** A failure becomes a warning for the reviewer, never a silent rejection.
   - Each value appears in its snippet.
   - ISO 6346 check digit on container numbers.
   - Lines sum to the printed totals.
   - Volume ≈ L×W×T×sheets.
   - Plausible density.
   - BoL weight ≈ packing-list weight.
   - Normalize look-alike Cyrillic characters, decimal commas and space thousands separators.
3. **Merge** on `container_number`, so documents can arrive in any order.
   - A packing list creates the container, or adds packs to it. If the container already has packs, the reviewer chooses Replace or Skip.
   - A BoL creates skeleton containers or updates BoL #, ETA and status.
   - POs are never touched.
4. **Schema** (`0004`): `documents` holds the hash, S3 key, status, extraction and warnings (`jsonb`). `document_shipments` links one document to many containers. It replaces `attachments`.
5. **Accuracy.** Reviewer corrections are stored. Accuracy is tracked per vendor, using fixtures kept outside the repo. Auto-apply comes only for vendors with a clean record.

## 8. Hosting (planned)

Elastic Beanstalk single instance (Docker), with TLS on the instance, RDS Postgres provisioned separately from EB, and a private, versioned S3 bucket with presigned 5–15 min downloads. Secrets live in SSM Parameter Store and are read through a narrowly scoped IAM role. Costs about $30/month.

Deploy by running migrations, then starting the new version.

**Before launch:**
- login is built
- nothing public in RDS or S3
- HTTPS enforced
- no secrets in git

Other roadmap items:
- attachment endpoints
- login: opaque session cookie, 7-day sliding expiry; JWT rejected (single API, revocation)
- frontend catch-up (§5)
- later: an audit log, roles, ETA notifications, lookup tables for mills

## 9. Decisions

| Decision | Why |
|---|---|
| chi + pgx, hand-written SQL in `store/` | Few queries; the dynamic list needs hand-built SQL anyway |
| Allowlists for identifiers, placeholders for values | Identifiers are the injection risk; a query builder wouldn't remove the allowlist |
| Migrations outside the API | Reviewed and rolled out separately; no startup race |
| `updated_at` via trigger | Correct on every write path; the basis for ETags |
| Exact decimals, `date` columns | No float drift; BoL dates have no time of day |
| Four-state `status` | "At port, not collected" is a real state |
| `fulfillment_type` + `warehouse_name` | Three warehouses |
| Session cookies, not JWT | Single API, clean revocation |
| *(2026-11)* One row per container, one row per pack, PO per pack | The client works from packing lists and sells packs individually |
| *(2026-11)* Grade verbatim, sizes in numeric mm | Grade notation varies by mill; dimensions stay sortable |
| *(2026-11)* Ingestion: pluggable extractor + Go checks + human apply | Formats vary and some PDFs have no text layer. Trust comes from the checks |
| *(2026-11)* Extractor: Claude Opus 5.5 | Reads any layout or language, including PDFs with no text layer, with no per-format code. ~$0.05–0.15 per document |

## 10. Conventions

- **Commits:**
  - Conventional prefixes (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`, `ci:`), with an optional scope.
  - **No AI-attribution trailers.**
- **Workflow:** feature branch → PR → CI green → merge.
- **Go:**
  - Run `make lint`.
  - Every file has a header and every function a doc comment.
  - SQL goes in `store/`, HTTP in `httpapi/`.
- **Schema:** follow [`database/README.md`](../database/README.md). Update §3 and §5 when the model changes meaning.
