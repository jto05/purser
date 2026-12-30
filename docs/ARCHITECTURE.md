# TransitLog Architecture

TransitLog tracks plywood an importer has in transit: what's on the water, when it lands, and which of it is sold. This doc explains how the parts fit together and the rules that hold them together. Details live in the component docs:

- [`backend/README.md`](../backend/README.md) — running the API, config, endpoint reference
- [`database/README.md`](../database/README.md) — migration commands, schema-change rules
- [`frontend/README.md`](../frontend/README.md) — running the UI

**Built vs planned.** The data model is one row per **container**, with one row per physical **pack** inside it (§3). Next is PDF ingestion (§7). Anything marked *planned* is design only.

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
database/             migrations/, seed/, docker-compose.yml (dev Postgres), Makefile
frontend/             src/App.tsx; Dockerfile + Caddyfile for the production web image
docker-compose*.yml   production-like stack (§6.1); Makefile has the prod-* targets
deploy/local/         config for the local stand-ins (S3 credentials)
docs/reference/       sample documents: local only, never committed (real client data)
```

## 3. Data model

| Migration | State | Contents |
|---|---|---|
| `0001_init` | built | `shipments`, `attachments`, `users`, `sessions`; `pg_trgm`, `pgcrypto` |
| `0002_search_and_integrity` | built | search index, warehouse-name CHECK, `updated_at` trigger |
| `0003_containers_packages` | built | one row per container (unique `container_number`, non-unique `bol_number`); `packages` |
| `0004_documents` | built | `documents` (unique `sha256`), `document_shipments` links; drops `attachments` |
| `0005` | planned | ingestion columns on `documents` (§7) |

### 3.1 Containers and packs

The client works from packing lists and sells packs out of containers:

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

`shipments` is one row per container (the name predates the model). Notable columns:
- `price` is `numeric(12,2)`: exact, and sent as a JSON string.
- `order_date` / `eta` are `date`, not timestamps.
- `status` CHECK: `ordered | in_transit | arrived_port | delivered`.
- `fulfillment_type` CHECK: `client_pickup | warehouse_storage`. `warehouse_name` is required for `warehouse_storage`, because the client has three warehouses.
- `updated_at` on both tables is maintained by a trigger and never set by the API.
- Rows that existed before 0003 got the placeholder `container_number = 'UNKNOWN-' || id`.

Rules:
1. **One `packages` row per physical pack.** Grouped input ("40 packs", the `count` field) is expanded into 40 rows, so selling 10 means tagging 10 rows rather than splitting one.
2. **Purchased ⇔ `customer_po_number IS NOT NULL`.** There is no boolean. The API returns a derived `purchased` on each pack and `package_count` / `purchased_count` on each container.
3. **Only people set customer POs.** Ingestion never writes them.

### 3.2 Other tables

- `documents`: one row per uploaded PDF, holding metadata and the S3 key (`documents/<id>.pdf`), never the bytes. `sha256` is unique, so re-uploading a file returns the existing document.
- `document_shipments`: links documents to containers, many to many, because one BoL covers several containers. Deleting either side removes only the link.
- `users` / `sessions`: for the planned login. Not used yet.

Full columns are in `database/migrations/`.

## 4. Backend

**Dependency rule:** `cmd/api → httpapi → store → pgx`. Everything may import `domain`, and `domain` imports nothing internal. `httpapi` never contains SQL; `store` never knows about HTTP.

**Middleware**, in order:
1. `RequestID`
2. a JSON request logger
3. `Recoverer`
4. `Timeout(30s)`, which also cancels in-flight queries. A document upload gets a fresh 30 s to save the file once it has been received

**Handler pattern:** parse → `Normalize()` → store call → `writeJSON`, or `writeStoreError` on failure. `ShipmentInput.Normalize()` and `PackageInput.Normalize()` are the only validation paths. `decodeJSON` caps the body at 1 MB and rejects unknown fields and trailing data.

**Transactions:** creating a container with `packages[]` and `assign-po` are all-or-nothing. Store code that must run inside a transaction takes a `querier`, which both the pool and a `pgx.Tx` satisfy.

**Error → status**, mapped in one place (`writeStoreError`):

| Error | HTTP |
|---|---|
| `domain.ValidationError` (incl. CHECK/NOT NULL via `translate`) | 400 |
| `store.ErrNotFound`, `store.ErrPackageNotFound`, `store.ErrDocumentNotFound`, `store.ErrLinkNotFound` (incl. a pack or link pointing at a missing row, FK `23503`) | 404 |
| `store.ErrDuplicateContainer`, `store.ErrDuplicatePack`, `store.PacksSoldError` (also lists `package_ids`) | 409 |
| `store.ErrStale`, `store.ErrStalePackage` (stale `If-Match`) | 412 |
| anything else | 500, logged with the request ID; the client sees a generic message |

**SQL safety.** Values only ever go in as `$n` parameters. Sort and filter columns come from the allowlists in `store/list.go`, so an unknown key is a 400. `escapeLike` makes `%` and `_` match literally. Ordering is `<col> <dir> NULLS LAST, id` so pages stay stable.

**Search index contract.** Search matches container fields, or any pack's number or PO, through a `UNION` so each side can use its own trigram index. `store.searchExpr` / `packageSearchExpr` must be textually identical to the `idx_shipments_search` / `idx_packages_search` expressions, or Postgres won't use them. `TestSearchUsesTrigramIndex` enforces both. Changing the searchable fields therefore needs a migration *and* a code change.

**Optimistic concurrency.** The ETag is `updated_at` in Unix microseconds. Shipment PUT and PATCH honor `If-Match`, and PATCH also guards its own read-modify-write. Pack PUT requires `If-Match` (428 without it), and `assign-po` locks the packs and refuses any already sold under a different PO, so a sale is never silently overwritten. This relies on the `updated_at` trigger.

**Documents.** Uploads are proxied through the API, which checks the `%PDF-` signature and the 20 MB cap; downloads are a 302 to a 5-minute presigned S3 URL. The order keeps rows and objects consistent: upload stores the object before the row (and deletes it only once the row is confirmed absent), delete removes the row before the object. A failure in between leaves only an unreferenced object. Re-uploading a known file writes its object again, which repairs a missing one. `httpapi.FileStore` is the storage interface, faked in tests. Without `S3_BUCKET`, upload, download and delete answer 503.

**CSV export** (`/api/shipments/export.csv`) takes the list filters, ignores paging, and reads rows through `store.Each`. The file is built in memory before anything is sent, so a failure is a 500, never a truncated download. Text cells that a spreadsheet would run as a formula get a leading `'`.

**Shutdown:** on SIGTERM the server drains in-flight requests for 20 s.

Routes and payloads: [`backend/README.md`](../backend/README.md#api-reference).

## 5. Contracts — change both sides together

| If you change… | …also change |
|---|---|
| a `shipments` column | `shipmentColumns`, `scanShipment`, `inputArgs` (`store/shipments.go`), the INSERT in `CreateWithPackages`; `domain.ShipmentInput`; `exportHeader`/`csvRow` (`httpapi/export.go`) |
| a `packages` column | `packageColumns`, `scanPackage`, `packageInputArgs` (`store/packages.go`); `domain.PackageInput` |
| a `documents` column | `documentColumns`, `scanDocument` (`store/documents.go`); `domain.Document` |
| `status` / `fulfillment_type` values | the constants and `Valid()` in `domain/shipment.go` |
| `idx_shipments_search` / `idx_packages_search` | `searchExpr` / `packageSearchExpr` (`store/list.go`) |
| a unique or FK constraint name | `translate` (`store/errors.go`) |
| the `updated_at` trigger | don't: ETags depend on it |
| a sortable/filterable column | the allowlists in `store/list.go` |

**JSON contract for the frontend:**
- The list returns `{items, total, page, page_size}`.
- `price` is a decimal string.
- Dates are `"YYYY-MM-DD"` or `null`.
- Errors are `{"error": msg}`.
- Send the `ETag` back as `If-Match`.
- Sort, filter and page on the server.

`frontend/src/App.tsx` still has gaps against this contract: it loads every page and sorts on the client, sends no `If-Match` when saving a shipment, and has no document screens. The changes are listed in [`backend/README.md`](../backend/README.md#changes-for-the-frontend).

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
- `frontend.yml` lints, type-checks and builds the frontend.
- `database.yml` runs `make check`.

### 6.1 Production-like stack

`make prod-up` (repo root) runs the production images with local stand-ins for the AWS services, at `https://localhost`:

| Service | Image | On AWS |
|---|---|---|
| `web` | Caddy: TLS, the built SPA, `/api` → `api` | same image |
| `api` | Go binary, distroless, non-root | same image |
| `migrate` | golang-migrate, must succeed before `api` starts | deploy step |
| `postgres` | Postgres 16 | RDS |
| `s3` + `s3-init` | SeaweedFS (S3-compatible, real credentials) + bucket creation | S3 |

- `docker-compose.yml` holds only what runs on AWS; `docker-compose.local.yml` adds the stand-ins. Config comes from `.env.prod`, created from `.env.prod.example` on first run. These are the same variables SSM will supply on AWS.
- On AWS, `S3_ENDPOINT` / `S3_PUBLIC_ENDPOINT` and the access keys stay empty: the SDK uses real S3 and the instance role.
- Other targets: `prod-seed` (sample data), `prod-logs`, `prod-ps`, `prod-psql`, `prod-down`, and `prod-reset` (also deletes data and certificates).
- The site and S3 listen on `127.0.0.1` only. `make prod-up WEB_BIND_ADDRESS=0.0.0.0` opens the site to your network.
- Browsers warn about Caddy's local certificate. Trust it once with `docker compose -p transitlog-prod cp web:/data/caddy/pki/authorities/local/root.crt .`, then import `root.crt` into your OS or browser.
- Not simulated: IAM, VPC and security groups, EB health and deploys, real DNS and certificates. Those need a real AWS staging environment.
- Storage integration test against the stack: `TEST_S3_ENDPOINT=http://localhost:8333 AWS_ACCESS_KEY_ID=localaccesskey AWS_SECRET_ACCESS_KEY=localsecretkey go test ./internal/storage/`.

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

Full client workflow and design: [`INGESTION.md`](INGESTION.md). Upload, storage and linking (`POST /api/documents`, §3.2) are built; the steps below are not.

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
4. **Schema** (`0005`): adds status, doc type, extraction and warnings (`jsonb`) to `0004`'s `documents`.
5. **Accuracy.** Reviewer corrections are stored. Accuracy is tracked per vendor, using fixtures kept outside the repo. Auto-apply comes only for vendors with a clean record.

## 8. Hosting (planned)

Elastic Beanstalk single instance (Docker), with TLS on the instance, RDS Postgres provisioned separately from EB, and a private, versioned S3 bucket with presigned 5–15 min downloads. Secrets live in SSM Parameter Store and are read through a narrowly scoped IAM role. Costs about $30/month.

Deploy by running migrations, then starting the new version. The images and `docker-compose.yml` from §6.1 are what EB runs: push both images to ECR, point `docker-compose.yml` at the ECR tags, and run `migrate` as an EB pre-deploy hook.

**Before launch:**
- login is built
- nothing public in RDS or S3
- HTTPS enforced
- no secrets in git

Other roadmap items:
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
| One row per container, one row per pack, PO per pack (2026-11) | The client works from packing lists and sells packs individually |
| Grade verbatim, sizes in numeric mm (2026-11) | Grade notation varies by mill; dimensions stay sortable |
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
