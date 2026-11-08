# TransitLog Architecture

TransitLog tracks plywood shipments for an import business, built around the
Bill of Lading (BoL). Each BoL becomes one searchable, sortable, editable
shipment record, with the source PDF stored alongside it.

This document is for developers working on the code. It explains how the
pieces are structured, how they connect, and which rules hold them together.
Per-component docs go deeper:

| Doc | Covers |
|---|---|
| [`backend/README.md`](../backend/README.md) | Running the API, configuration, full endpoint reference |
| [`database/README.md`](../database/README.md) | Schema ownership, migration commands, rules for schema changes |
| [`frontend/README.md`](../frontend/README.md) | Running and building the React app |

---

## 1. Status at a glance

| Area | State |
|---|---|
| Postgres schema + migrations | **Built**: `shipments`, `attachments`, `users`, `sessions`; search index; integrity checks |
| Shipments API (CRUD, list/search/filter/sort, PATCH, CSV export, typeahead) | **Built and tested** |
| React UI (table, sort, create/edit form, theme toggle) | **Early**: talks to the API but predates the current list format (see §6.3) |
| Attachment upload/download endpoints | Not built. Schema and S3 wrapper exist |
| Login / sessions | Not built. Schema exists. **Do not deploy the API publicly until this lands.** |
| PDF ingestion (email → extraction → review queue) | Designed, not built (see §10) |
| AWS deployment | Not built (target design in §9) |

---

## 2. System overview

```
                     ┌───────────────────────────── today ──────────────────────────────┐
                     │                                                                   │
  Browser ──HTTP──▶  │  frontend/ (Vite + React)  ──/api/*──▶  backend/ (Go API)  ──SQL──▶  Postgres
                     │   dev: Vite proxies /api                 │                         (schema owned by
                     │   to localhost:8080                      └──S3 SDK──▶ S3 bucket     database/)
                     │                                             (PDFs; endpoints TBD)  │
                     └───────────────────────────────────────────────────────────────────┘

  planned: email ─▶ S3 inbox ─▶ extraction (Textract + Go parsers) ─▶ review queue ─▶ shipments
```

The repository holds three independently owned parts that meet at two
contracts:

- **database ↔ backend:** the Postgres schema. The backend queries tables
  directly, with no ORM, so column names, types and some indexes are a public
  interface (§6.1).
- **backend ↔ frontend:** the JSON REST API under `/api` (§6.2).

---

## 3. Repository layout

```
transitlog/
├── backend/                 Go API (module "transitlog/backend")
│   ├── cmd/api/main.go      entry point: config → DB pool → S3 → HTTP server → graceful shutdown
│   ├── internal/
│   │   ├── config/          environment-variable loading
│   │   ├── domain/          core types + validation; no DB or HTTP imports
│   │   ├── store/           every SQL query; Postgres error translation
│   │   ├── httpapi/         router, middleware, handlers, JSON/CSV encoding
│   │   ├── storage/         S3 wrapper (upload, delete, presigned download)
│   │   └── testdb/          integration-test helper: isolated, migrated schema
│   └── Makefile             run, build, test, test-integration, lint, db-up/down
├── database/
│   ├── migrations/          golang-migrate files NNNN_name.{up,down}.sql
│   ├── seed/dev_seed.sql    dev-only sample rows (the reference BoLs)
│   ├── docker-compose.yml   local Postgres 16 + one-shot migrate container
│   └── Makefile             up, migrate-*, seed, reset, psql, check
├── frontend/                Vite + React 19 + TypeScript SPA (src/App.tsx)
├── docs/
│   ├── ARCHITECTURE.md      this file
│   └── reference/           sample BoLs used to derive the data model
└── .github/workflows/       backend.yml (lint + tests), database.yml (migration round trip)
```

Every Go file opens with a package doc or a file header, and every function
has a doc comment. `go doc ./internal/<pkg>` is a quick way to read a
package's API.

---

## 4. Data model

The schema lives in [`database/migrations/`](../database/migrations/).

**`shipments`** has one row per BoL:

| Column | Type | Notes |
|---|---|---|
| `id` | uuid PK | `gen_random_uuid()` |
| `bol_number` | text, **unique** | Required. Duplicates return 409 |
| `item_product`, `mill`, `destination`, `notes` | text, `''` default | Free text. `mill`/`destination`/`warehouse_name` feed the typeahead endpoints |
| `price` | numeric(12,2) | Exact decimal. Go: `decimal.NullDecimal`. JSON: string |
| `price_currency` | char(3) | Defaults to `USD` |
| `order_date`, `eta` | **date** | Not timestamps. Go: `domain.Date`. JSON: `"YYYY-MM-DD"` |
| `status` | text + CHECK | `ordered` · `in_transit` · `arrived_port` · `delivered` |
| `client_purchased` | bool | |
| `customer_po_number` | text, nullable | |
| `fulfillment_type` | text + CHECK | `client_pickup` · `warehouse_storage` |
| `warehouse_name` | text, nullable | CHECK: required when `fulfillment_type = warehouse_storage` (the client has three warehouses) |
| `total_containers`, `total_gross_weight_kg`, `total_cbm` | nullable | BoL summary totals. A per-container child table is deferred |
| `created_at`, `updated_at` | timestamptz | `updated_at` is set by the `shipments_set_updated_at` trigger, never by the API |

Indexes: unique `bol_number`; btree on `eta`, `order_date`, `status`; and
`idx_shipments_search`, a `pg_trgm` GIN index over
`bol_number || item_product || mill || destination || notes || customer_po_number`
that backs free-text search (§5.4).

**`attachments`** is 1:N with shipments (`ON DELETE CASCADE`). It stores the
S3 key, original filename, content type and size, never file bytes. S3 keys
are `shipments/{shipment_id}/{attachment_id}.pdf`, UUIDs only.

**`users` / `sessions`** exist for the planned login: opaque session tokens,
stored hashed, with a sliding expiry. No code reads or writes them yet.

Migrations are applied by the `migrate` CLI as an explicit step (locally
`make db-up`; in production a deploy step before the new API starts). The
API binary never runs migrations.

---

## 5. Backend

### 5.1 Layers and the dependency rule

```
cmd/api ──▶ httpapi ──▶ store ──▶ pgx ──▶ Postgres
   │           │          │
   │           └──────┬───┘
   │                  ▼
   │               domain          (imported by everyone; imports nothing internal)
   ├──▶ config
   └──▶ storage ──▶ AWS S3
```

| Package | Responsibility | Must not |
|---|---|---|
| `domain` | Types (`Shipment`, `ShipmentInput`, `Attachment`, `Date`, enums) and validation (`Normalize`) | Import pgx, net/http, or other internal packages |
| `store` | All SQL. Translates Postgres errors into `ErrNotFound` / `ErrDuplicateBOL` / `ErrStale` / `ValidationError` | Know about HTTP |
| `httpapi` | Parse requests → validate → call `store` → encode JSON/CSV. Maps errors to status codes | Contain SQL or inspect pgx error types |
| `storage` | S3 object operations and presigned URLs | Touch the database |
| `config` | Read environment variables | |
| `cmd/api` | Wire everything together and own the process lifecycle | Hold business logic |

This split keeps each part testable on its own. Validation rules can be
unit-tested without a database, and query building without a server.
Swapping the HTTP framework or the database driver only touches one package.

### 5.2 Package tour

**`domain/`**
- `shipment.go`
  - `ShipmentInput` holds the client-editable fields.
  - `Shipment` embeds it and adds `ID`, `CreatedAt` and `UpdatedAt`.
  - `Normalize()` is the **only** validation path. Create, PUT and PATCH all call it. It trims text, applies the defaults (status `ordered`, `client_pickup`, `USD`), enforces the warehouse rule, and checks that the price is non-negative, below 1e10 and rounded to cents. It also rejects negative container counts.
  - `ValidationError` marks a client mistake, which the API returns as a 400.
- `date.go`: `Date` is a nullable calendar date. It implements JSON marshalling (`"YYYY-MM-DD"`, with null or `""` meaning null) plus `sql.Scanner` / `driver.Valuer`. `ParseDate` parses query parameters.

**`store/`**
- `shipments.go`
  - `shipmentColumns` and `scanShipment` are the single place the column order is written down. Every SELECT and RETURNING uses both.
  - `Shipments` offers `List`, `Each` (streaming), `Get`, `Create`, `Update` (with an optional concurrency check), `Delete` and `DistinctValues`.
- `list.go`
  - `ListParams` is a validated list request.
  - `sortableColumns` and `filterableColumns` are the allowlists.
  - `buildWhere` / `buildListQuery` produce parameterized SQL plus a matching count query.
  - `searchExpr` is the search expression and must match the index (§5.4).
  - `escapeLike` makes `%` and `_` in search text match literally.
- `errors.go`: sentinel errors, and `translate`, which maps SQLSTATE 23505/23514/23502 to domain errors.

**`httpapi/`**
- `router.go`: `Server` (its dependencies), `NewServer`, `Router()` (the middleware stack and route table), `requestLogger` and `/healthz`.
- `shipments.go`
  - The handlers for `/api/shipments` and `/api/meta/*`.
  - `parseListParams` turns query strings into `ListParams`. It rejects bad parameters with a 400 rather than ignoring them.
  - The ETag and `If-Match` helpers.
  - `shipmentRequest` accepts and ignores `id`/`created_at`/`updated_at`, so a client can PUT back an object it just fetched.
- `respond.go`
  - `writeJSON` / `writeError`.
  - `decodeJSON`: 1 MB cap, unknown fields rejected, trailing data rejected.
  - `writeStoreError`: maps errors to status codes.
  - `serverError`: logs the error, returns a generic 500.
- `export.go`: streaming CSV export, with per-column formatters.

**`storage/`**: `Store` wraps the S3 client: `Upload`, `Delete`,
`PresignedDownloadURL` and `Key`. It's built at startup only when `S3_BUCKET`
is set. Otherwise `Server.files` is nil.

**`testdb/`**: `New(t, schema)` creates a fresh schema, puts it first on
`search_path`, and applies every `*.up.sql`. `Truncate` clears the tables
between tests.

### 5.3 Request lifecycle

Middleware runs in this order for every request (`router.go`):

1. `middleware.RequestID` tags the request with an ID, used in every log line.
2. `requestLogger` writes one JSON log line per request: method, path, status, bytes, duration.
3. `middleware.Recoverer` turns a panic into a 500 instead of crashing the process.
4. `middleware.Timeout(30s)` cancels the request context, which also cancels in-flight queries.

As an example, here's what happens for `PATCH /api/shipments/{id}` with `If-Match: "1762500000000000"`:

```
handlePatchShipment
 ├─ shipmentID()            parse the UUID from the path                     → 400 if invalid
 ├─ parseIfMatch()          ETag → updated_at timestamp                      → 400 if malformed
 ├─ store.Get()             load the current row                             → 404 if missing
 ├─ decodeJSON(&req)        decode the body *over* the current values (merge-patch:
 │                          absent fields keep their value, explicit null clears)
 ├─ req.Normalize()         same validation as create/PUT                    → 400
 ├─ store.Update(id, in, ifMatch)
 │     UPDATE … WHERE id=$18 AND ($19 IS NULL OR updated_at=$19) RETURNING …
 │     no row → Get() to tell "changed by someone else" (ErrStale → 412)
 │              from "deleted" (ErrNotFound → 404)
 │     constraint violation → translate() → ErrDuplicateBOL (409) / ValidationError (400)
 └─ writeShipment()         200 + JSON body + new ETag
```

Every handler follows the same pattern: parse, validate, store call, then
either `writeShipment`/`writeJSON` on success or `writeStoreError` on
failure. A new endpoint should follow it too.

### 5.4 Key mechanisms

**Error mapping.** Errors travel up as typed values and turn into a status
code in exactly one place, `writeStoreError`:

| Error | Raised by | HTTP |
|---|---|---|
| `domain.ValidationError` | `Normalize`, `decodeJSON`, `translate` (CHECK / NOT NULL) | 400 |
| `store.ErrNotFound` | `Get`, `Update`, `Delete` | 404 |
| `store.ErrDuplicateBOL` | `translate` (unique `bol_number`) | 409 |
| `store.ErrStale` | `Update` with a stale `If-Match` | 412 |
| anything else | driver, network, bugs | 500. Logged with the request ID; the client sees only `"internal server error"` |

Malformed query parameters (`parseListParams`, `parseIfMatch`, `shipmentID`)
are rejected with a 400 directly in the handler.

**List, search and SQL safety.** User input reaches SQL only as bound
`$n` parameters. Identifiers (sort and filter columns) come only from the
allowlists in `list.go`, so an unknown `sort` is a 400, never interpolated
into the query. Filter keys are applied in sorted order, so the same request
always produces the same SQL. Free-text columns (`mill`, `destination`,
`warehouse_name`) filter case-insensitively; enum columns compare exactly.
Results are ordered by `<sort col> <dir> NULLS LAST, id ASC`. The `id`
tiebreaker keeps pages stable when many rows share an ETA. The list response
is `{items, total, page, page_size}` (default 50, max 200).

**The search index contract.** Postgres uses `idx_shipments_search` only when
the query's expression is *textually identical* to the index expression.
`store.searchExpr` mirrors the migration, and `TestSearchUsesTrigramIndex`
runs `EXPLAIN` with seq scans disabled, failing if the index stops being
used. To change which fields are searchable, you need **both** a new
migration and an update to `searchExpr`.

**Optimistic concurrency.** A shipment's ETag is `"<updated_at in Unix
microseconds>"`. Postgres stores microseconds, so it round-trips exactly.
PUT and PATCH accept `If-Match`; a mismatch returns 412. PATCH guards its own
read-modify-write with the `updated_at` it just read, even without
`If-Match`, so two concurrent patches can't silently overwrite each other.
This only works because the database trigger bumps `updated_at` on every
update.

**CSV export.** `GET /api/shipments/export.csv` accepts the same filters as
the list endpoint, ignores pagination, and streams rows through `store.Each`,
so memory use stays flat however large the export. Once the first byte is
sent, errors can only be logged, and the client receives a truncated file.

**Startup and shutdown (`cmd/api`).** Startup runs in this order:
1. `config.Load` (requires `DATABASE_URL`).
2. Create the pgx pool, then ping it within 10 s, so a bad URL fails at boot.
3. Set up S3 (optional).
4. Start `http.Server` with timeouts: 5 s for read headers, 60 s for read and write, 120 s idle.

SIGINT or SIGTERM (which Elastic Beanstalk sends on deploy) triggers
`Shutdown` with a 20 s drain.

### 5.5 API surface

| Method | Path | Purpose |
|---|---|---|
| GET | `/healthz` | 200 if Postgres answers a ping, else 503 |
| GET | `/api/shipments` | List: `q`, `status`, `fulfillment_type`, `mill`, `destination`, `warehouse_name` (repeat or comma-separate for OR), `eta_from/to`, `order_date_from/to`, `sort`, `dir`, `page`, `page_size` |
| POST | `/api/shipments` | Create → 201 + `Location` + `ETag` |
| GET | `/api/shipments/export.csv` | CSV of the filtered view |
| GET / PUT / PATCH / DELETE | `/api/shipments/{id}` | Read / full replace / merge-patch / delete |
| GET | `/api/meta/{mills,destinations,warehouses}` | Up to 100 distinct values, for typeahead |

Request and response details are in
[`backend/README.md`](../backend/README.md#api-reference). Routes accept an
optional trailing slash.

---

## 6. Integration contracts

These are the places where a change on one side silently breaks the other.
Check this list when you touch any of them.

### 6.1 Database ↔ backend

| If you change… | …you must also change |
|---|---|
| A `shipments` column (add / rename / type) | `shipmentColumns`, `scanShipment` and `inputArgs` in `store/shipments.go`, the `INSERT`/`UPDATE` statements, `domain.ShipmentInput`, and `exportHeader`/`csvRow` in `httpapi/export.go` |
| `status` / `fulfillment_type` CHECK values | The `Status` / `FulfillmentType` constants and `Valid()` in `domain/shipment.go` |
| `idx_shipments_search` | `searchExpr` in `store/list.go` (the test enforces this) |
| The `bol_number` unique constraint name | `translate` in `store/errors.go`, which matches `shipments_bol_number_key` |
| The `updated_at` trigger | Optimistic concurrency depends on it. Don't remove it |
| `order_date` / `eta` types | `domain.Date` assumes `date`, not `timestamptz` |
| Sortable / filterable / distinct columns | The allowlists in `store/list.go` and `distinctColumns` in `store/shipments.go` |

Schema changes follow the rules in
[`database/README.md`](../database/README.md#rules-for-schema-changes): never
edit a merged migration, always write a working `.down.sql`, and roll out
breaking changes in two steps.

### 6.2 Backend ↔ frontend (JSON)

- **List response** is an envelope, `{items: Shipment[], total, page, page_size}`, not a bare array.
- **`price`** comes back as a JSON **string** holding an exact decimal (`"45000.1"`). Requests may send a string or a number. Parse it for display, but don't do arithmetic on it as a float.
- **Dates** are `"YYYY-MM-DD"` or `null`. **Timestamps** are RFC 3339.
- **Unknown fields are rejected** (400), so the request type must match `ShipmentInput` exactly. `id`, `created_at` and `updated_at` are tolerated and ignored.
- **Errors** always come back as `{"error": "<message>"}`, and the message is safe to show to users.
- **Concurrency:** read the `ETag` response header and send it back as `If-Match` on PUT/PATCH. On 412, reload and ask the user to retry.
- **Sorting, filtering and paging belong on the server.** Pass them as query parameters rather than fetching everything.

In development, Vite proxies `/api` to `http://localhost:8080`
(`frontend/vite.config.ts`), so the browser sees one origin and no CORS
setup is needed. In production the plan is to serve the built SPA and the
API from the same origin as well.

### 6.3 Known gaps on the frontend side

`frontend/src/App.tsx` was written against an earlier API and doesn't match
§6.2 yet:

1. `GET /api/shipments/` is read as `Shipment[]`. With the envelope, it needs to read `data.items`; until then the table fails to load.
2. Sorting happens client-side, over the first page only (50 rows by default). It should pass `sort`/`dir`/`page` to the API.
3. `price` is typed as `number`, but the API returns a string.
4. PUT doesn't send `If-Match`, so concurrent edits fall back to last-write-wins.

---

## 7. Testing and CI

| Layer | Where | Needs a DB |
|---|---|---|
| Validation, `Date` JSON | `internal/domain/domain_test.go` | no |
| Query builder (SQL text, args, escaping, determinism) | `internal/store/list_test.go` | no |
| Search uses the trigram index | `internal/store/index_test.go` | yes |
| Full HTTP API (CRUD, 400/404/409/412/500, search/filter/sort/paging, CSV) | `internal/httpapi/api_test.go` | yes |

Database-backed tests are skipped unless `TEST_DATABASE_URL` is set. Each
test package uses its own schema (`httpapi_test`, `store_test`), created and
migrated by `testdb.New`, so the tests are safe to point at a dev database
and can run in parallel.

```bash
cd backend
make lint               # gofmt + go vet
make test               # unit tests only
make test-integration   # starts local Postgres, runs everything
cd ../database && make check   # migrations: up → down all → up → seed
```

CI runs on GitHub Actions:
- **`backend.yml`** runs `make lint` and the full test suite against a Postgres 16 service container. It triggers on changes to `backend/**` or `database/migrations/**`.
- **`database.yml`** runs `make check`. It triggers on changes to `database/**`.

---

## 8. Local development

```bash
# 1. Database (Docker): start Postgres, apply migrations, load seed data
cd backend && make db-up

# 2. API on :8080
cp .env.example .env && set -a && source .env && set +a
make run

# 3. Frontend on :5173 (proxies /api to :8080)
cd ../frontend && npm install && npm run dev
```

Local connection string:
`postgres://transitlog:transitlog@localhost:5432/transitlog?sslmode=disable`.
`make -C database reset` wipes the database and reseeds it.

---

## 9. Hosting and storage (target design)

Not deployed yet. These are the decisions already made:

- **Compute:** AWS Elastic Beanstalk, single instance, Docker platform. It costs the same as raw EC2, handles the instance and proxy wiring, and the same image moves to ECS/Fargate later. TLS is handled on the instance (Caddy or nginx with certbot), since single-instance mode has no load balancer.
- **Database:** RDS Postgres (`pg_trgm` is supported), provisioned **separately** from EB so that rebuilding the environment can't delete it. Private subnets only, automated backups on.
- **Files:** one private S3 bucket per environment, with Block Public Access, default encryption and versioning on. Downloads use short-lived (5–15 min) presigned GET URLs. Uploads are proxied through the API so it can enforce PDF-only and a size limit.
- **Secrets and access:** SSM Parameter Store (SecureString), read through the instance's IAM role. The role is scoped to `s3:GetObject/PutObject/DeleteObject` on `arn:aws:s3:::<bucket>/shipments/*`. No static keys. Session Manager instead of SSH.
- **Cost:** roughly $27–30/month (EC2 t4g.small, RDS db.t4g.micro, S3, Route 53).
- **Deploy order:** run migrations against RDS → start the new API version. EB sends SIGTERM to the old version, and the API drains in-flight requests (§5.4).

Pre-launch checklist: login implemented, nothing in RDS or S3 publicly
reachable, HTTPS enforced, no secrets in git history.

---

## 10. Roadmap

**Next (Phase 1 completion)**
1. **Attachment endpoints:**
   - `POST /api/shipments/{id}/attachments` (multipart, PDF-only, size-capped, through `storage.Store.Upload`)
   - `GET …/attachments/{aid}/download-url` (presigned)
   - `DELETE …/attachments/{aid}`
   - Shipment deletion should also remove the S3 objects. Today the cascade removes only the rows.
2. **Login:** opaque session cookie (httpOnly, Secure, SameSite), backed by the `sessions` table, with a sliding 7-day expiry, revoked by deleting the row. The routes are `POST /api/auth/login` and `/logout`, plus middleware guarding `/api`. JWT was rejected: there's a single API, so it adds a revocation problem for no benefit.
3. **Frontend:** fix the gaps in §6.3, then add server-driven filters, attachments and login.

**PDF ingestion (the automation goal).** BoLs arrive by email in many
issuer-specific layouts, so the design avoids per-format code:

```
email (SES) ─▶ S3 inbox ─▶ extractor ─▶ normalize + validate ─▶ review queue ─▶ shipments
                            │                                     (human approves / fixes
                            └─ Textract AnalyzeDocument            low-confidence fields)
                               (QUERIES) + Go parsers for
                               containers, dates, PO numbers
```

- **Pluggable extractor:** the extractor sits behind an internal `extract` interface, so Textract (~$15–23 per 1,000 documents) can be swapped for an LLM later.
- **Our own checks on top of extraction:**
  - Validating container numbers with the ISO 6346 check digit.
  - Recomputing totals rather than trusting the printed ones. One sample BoL prints the wrong gross weight.
  - Normalizing look-alike characters, such as a Cyrillic "РО" before PO numbers.
  - Telling house BoLs from master BoLs.
- **Approval first:** nothing reaches `shipments` without approval until accuracy is proven.
- **Still to do:** a one-day spike on the reference documents will decide go or no-go before the schema work (a new migration for ingestion jobs and extracted fields).

**Later (Phase 2+):**
- A `containers` child table, if per-container queries are needed.
- `mills` / `destinations` as reference tables, if free-text drift becomes a problem.
- An audit log.
- Roles (viewer vs. editor).
- ETA notifications.
- Fargate, once a single instance isn't enough.

---

## 11. Decision log

| Decision | Rationale |
|---|---|
| chi router | Thin, `net/http`-compatible, good sub-routers and middleware. Gin/Echo add little for a small CRUD API |
| pgx + hand-written SQL in `store/` (sqlc was planned, not adopted) | Only a handful of fixed queries. The dynamic list query needs hand-built `WHERE`/`ORDER BY` either way. Keeping all SQL in one package keeps it reviewable. Revisit sqlc if the query count grows |
| Allowlists for identifiers, placeholders for values | Identifiers are the real injection risk. A query-builder library wouldn't remove the need for the allowlist |
| Migrations run outside the API (golang-migrate CLI) | The schema can be reviewed and rolled out on its own, and no API instance races to migrate |
| `updated_at` maintained by a trigger | Correct on every write path, including manual SQL. The basis for ETags |
| Exact decimals for price, `date` for dates | Money must not drift through floats, and BoL dates have no time of day or timezone |
| Strict JSON decoding (unknown fields rejected, 1 MB cap) | Typos fail loudly instead of silently dropping data |
| 4-state `status` instead of the spec's boolean | "Arrived at port, not yet collected" is a real operational state |
| `fulfillment_type` + `warehouse_name` | The client runs three warehouses, so a boolean can't say which one |
| Container-level detail deferred | Summary totals cover current needs. Add the child table only when it's asked for |
| Elastic Beanstalk single instance + separate RDS | Low cost and low setup effort at ~2 concurrent users, with a clear path to Fargate |
| Session cookies, not JWT | Single API. Server-side sessions revoke cleanly |

---

## 12. Conventions

- **Commits:** use conventional prefixes (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`, `ci:`), with a scope where it helps (`feat(database): …`). **No AI-attribution trailers** (`Co-Authored-By` or session links) in this repo.
- **Branches:** work on a feature branch and merge to `main` via PR. CI must pass.
- **Go:** run `gofmt` and `go vet` (`make lint`). Every file starts with a package doc or file header, and every function has a doc comment saying what it does and any non-obvious contract. Keep SQL in `store/` and HTTP concerns in `httpapi/`.
- **Schema:** follow [`database/README.md`](../database/README.md). Update §4 and §6.1 of this document when the data model changes meaning.
