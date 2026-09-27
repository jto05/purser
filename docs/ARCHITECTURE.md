# TransitLog — Architecture & Project Spec

## Context

Example Client (or a similarly structured import/shipping operation) needs a system to track products in transit, replacing manual tracking of Bill of Lading (BoL) data. A Software Requirements Spec (mostly an unfilled template, but with a concrete field list and one explicit functional requirement — sort/filter by field) plus two real sample ocean BoLs were reviewed to ground this plan in actual data shapes, not guesswork. The user wants a Go backend, React frontend, hosted on AWS with some form of file storage for the source PDFs, and asked explicitly about feasibility and constraints — so this plan is opinionated but names the trade-offs and alternatives considered, including a second, adversarial review pass that challenged the first draft's hosting and security choices before being finalized here.

**Goal of this document:** a concrete, buildable v1 architecture plus a phased path beyond it — not final requirements sign-off. Several open questions (marked below) still need the user's answer before implementation starts.

---

## 0. Project Setup (do this first, before any of the above)

- **App name: TransitLog.**
- Initialize a git repository in `/home/jto/projects/planning` (or a renamed/new directory — confirm working-dir naming with the user if they want the folder itself renamed to `transitlog`).
- Commit conventions for this repo, per explicit user instruction:
  - **Do not sign commits with AI attribution** (no `Co-Authored-By` / session-link trailer) — overrides the default attribution behavior for this repo.
  - Use conventional commit prefixes: `feat:`, `fix:`, `test:`, `docs:`, `chore:`, `refactor:`, etc.
- First commit: scaffold only (README with the project name/one-line description, `.gitignore` for Go + Node, this plan's key decisions summarized or linked) — no application code yet, since none has been written.
- **Local only for now** — `git init` and commit locally; no remote (GitHub/GitLab) push until the user asks for one.

---

## 1. Data Model (Postgres)

Start flat; normalize additively once real usage justifies it.

**`shipments`** (one row per BoL):
- `id` uuid pk
- `bol_number` text, unique, indexed
- `item_product` text
- `mill` text (free text v1 — see below)
- `price` numeric(12,2), `price_currency` char(3) default `'USD'`
- `destination` text
- `order_date` date, `eta` date
- `status` enum: `ordered`, `in_transit`, `arrived_port`, `delivered` — richer than the SRS's literal binary field, because "arrived but not picked up" is operationally distinct from "in transit." Flagged as a deliberate deviation, not an assumption — confirm with user it fits how they think about shipment state.
- `client_purchased` boolean
- `customer_po_number` text, nullable
- `fulfillment_type` enum: `client_pickup`, `warehouse_storage` — **revised from the original `port_or_warehouse` enum** after the user confirmed the client operates **three separate warehouses**, so a two-value enum can't say *which* one. Free text v1 (like `mill`/`destination`), with a `GET /api/meta/warehouses` distinct-values endpoint for a typeahead.
- `warehouse_name` text, nullable — set when `fulfillment_type = warehouse_storage`; null when the client picks up directly
- `notes` text
- `total_containers` int, `total_gross_weight_kg` numeric, `total_cbm` numeric — nullable aggregates, captures real BoL summary data without committing to a child table yet
- `created_at`, `updated_at`

**`attachments`** (1:N — the PDFs):
- `id` uuid pk, `shipment_id` fk
- `s3_key`, `original_filename`, `content_type`, `size_bytes`, `uploaded_at`

**`sessions`** (auth, see §2):
- `id` (random 256-bit token, stored hashed), `user_id`, `created_at`, `expires_at`, `last_seen_at`

Indexes: unique `bol_number`; btree on `eta`, `order_date`, `status`; `pg_trgm` GIN index on `item_product`/`notes`/`customer_po_number` for free-text search (pg_trgm is explicitly supported on RDS Postgres — confirmed via AWS docs; **not** confirmed for Lightsail's managed Postgres, which matters for §4).

**Deferred to Phase 2 — don't build speculatively:**
- `containers` child table (container/seal number, per-container gross/tare/net weight, CBM) — real BoLs carry this, but the SRS doesn't ask for it. Add only once the user confirms they need per-container queries, not just the aggregate fields above.
- `mills`/`destinations` as real lookup tables with FKs — v1 keeps them free text plus a `GET /api/meta/mills` distinct-values endpoint for a typeahead (catches drift without hard-enforcing it). Promote to managed pick-lists if free-text typos become a real filtering problem.

PDFs are never stored as DB blobs — `attachments` only holds the S3 key + metadata.

---

## 2. Go Backend

- **Router: chi** — thin, `net/http`-compatible, solid middleware chain. Rejected gin/echo as unnecessary "magic" for a 3-table internal CRUD app; stdlib-only `http.ServeMux` (Go 1.22+) is a legitimate zero-dependency alternative if minimizing deps matters more than chi's sub-router/middleware ergonomics.
- **DB access: pgx v5 + sqlc** for fixed-shape queries (get/insert/update/delete); **hand-rolled `WHERE`/`ORDER BY` construction for the list/filter/sort endpoint**, guarded by a `map[string]string` allowlist of API filter/sort keys → real column names — checked and re-confirmed as the right call after review: a query-builder library (squirrel/goqu) wouldn't reduce injection risk here, since identifiers (not values) are the actual risk surface and both approaches need the same allowlist. Values always go through pgx placeholders. Revisit only if the filter surface grows into complex boolean/join logic (e.g., after `containers` lands).
- **Migrations:** golang-migrate, versioned SQL in `/database/migrations`, applied by the `migrate` CLI as an explicit deploy step — **not** embedded in or run by the API binary. This lets the schema be designed and reviewed independently of the Go/React code (see `database/README.md`).
- **S3:** `aws-sdk-go-v2`, presigned `GetObject` for downloads; uploads proxied through the backend in v1 (small files, low volume — validates PDF-only + size limit server-side before `PutObject`; move to presigned direct-to-S3 uploads only if volume/size grows).
- **Auth — decided, not left open: server-side opaque session token**, httpOnly/Secure/SameSite cookie, `sessions` row in Postgres, sliding 7-day idle expiration, revoked by row delete. JWT was explicitly rejected: no cross-service verification need exists (single monolith API), so JWT buys nothing and adds a revocation problem (refresh-token dance or a denylist that quietly reintroduces statefulness anyway). **The SRS is silent on auth, but shipping this fully open is not recommended** — mill pricing and customer PO data are business-sensitive; a session login is a few hours of work that closes a real exposure even for an "internal tool."

**Project layout:**
```
/cmd/api/main.go              — entrypoint, dependency wiring
/internal/config              — env/config loading
/internal/db/queries          — sqlc source + generated code
/internal/http                — router, handlers, middleware (incl. session auth)
/internal/storage             — S3 client wrapper, presign logic
/internal/domain               — shared structs/enums
```

**REST API surface:**
- `GET /api/shipments?sort=eta&dir=asc&status=in_transit&mill=...&q=...&page=&page_size=`
- `GET|POST|PUT|DELETE /api/shipments/{id}`
- `POST /api/shipments/{id}/attachments` (multipart, proxied)
- `GET /api/shipments/{id}/attachments/{attachment_id}/download-url` (presigned)
- `DELETE /api/shipments/{id}/attachments/{attachment_id}`
- `GET /api/meta/mills`, `GET /api/meta/destinations`, `GET /api/meta/warehouses`
- `POST /api/auth/login`, `POST /api/auth/logout`
- `GET /healthz`

---

## 3. React Frontend

- **Vite + React + TypeScript.** No SSR/Next.js needed — internal SPA over a REST API.
- **TanStack Query + TanStack Table (headless)** for server-driven sort/filter/pagination — deliberately not client-side filtering of a fetch-everything dataset, so it scales regardless of eventual data volume.
- **react-admin** was considered as an accelerant (this app matches its CRUD-table-over-REST use case closely) — not the default pick, since hand-built React gives more control and a simpler mental model for a small team, but worth a second look if build speed matters more than that control.
- **Layout:** single sortable/filterable table as the home view (the SRS's core explicit requirement), with a slide-over drawer for create/view/edit (Details / Attachments tabs) rather than separate routed pages.
- **Filter bar:** dropdowns for status/mill/destination (from `/api/meta/*`), date-range pickers for order date/ETA, free-text search against the trigram index.
- **Upload/download:** file picker → multipart POST to backend; download button hits the presigned-URL endpoint and opens it directly (bytes flow browser↔S3, not through the app server).
- **Cheap high-value add for Phase 1.5:** CSV export of the current filtered/sorted view — trivial given the list endpoint already supports the same query params.

---

## 4. AWS Hosting

**Recommendation for v1: AWS Elastic Beanstalk, single-instance mode (Docker platform), with a separately-provisioned RDS Postgres instance and a private S3 bucket.**

Why this over the alternatives considered:
- **Cost is identical to raw EC2+RDS** (EB itself is free — you pay standard EC2/RDS/S3 rates): roughly EC2 t4g.small ~$12 + RDS db.t4g.micro ~$14 + S3 (<$1) + Route53 ~$0.50 ≈ **$27-30/month**. (These per-unit rates were checked against current AWS pricing during planning; still worth a final glance at the live AWS pricing calculator before committing budget, since rates do shift.)
- EB's setup wizard handles instance profile/security-group/reverse-proxy wiring that a self-described AWS newcomer would otherwise hand-roll — meaningfully de-risks the "how feasible is this" question.
- **Forward-compatible:** using EB's Docker platform means the same container image lifts directly into ECS/Fargate later with no re-platforming, DNS cutover, or data migration — unlike Lightsail (below).
- Known gotcha to avoid: **do not let EB provision/own RDS's lifecycle** — deleting/rebuilding the EB environment can delete an RDS instance it created. Provision RDS separately and point env vars at it.
- Single-instance EB has no ALB, so TLS is still self-managed via Caddy or nginx+certbot on the instance (same as raw EC2) — the load-balanced EB tier adds real TLS/ACM handling but costs ~$20/month more.

**Legitimate runner-up: AWS Lightsail (bundled instance + managed Postgres).** Cost-competitive (roughly $12 instance + $15 managed DB per public pricing pages, though the exact current tier/price for a 2GB-class instance couldn't be fully pinned down via search during this review — **verify directly on the Lightsail pricing page before budgeting**) and has a simpler console with less manual wiring than even EB. Deliberately not the default pick because: (a) it's a separate, simplified resource model from standard EC2/RDS/VPC — growing into Fargate/ECS later means migrating, not resizing; (b) **`pg_trgm` extension support on Lightsail's managed Postgres is not confirmed in AWS's public docs** (it's well-documented and confirmed for RDS) — since the search feature depends on this extension, verify it directly in a Lightsail trial database before choosing this path. Pick Lightsail instead if the user wants the single simplest mental model and doesn't care about a future migration path — a defensible choice, just not the default here.

**Option B — Fargate + ALB + RDS + S3/CloudFront** (for later, once real uptime/scale needs justify it): Fargate compute ~$9 + ALB ~$18-22 + RDS ~$14 + S3/CloudFront ~$1-5 ≈ **$45-50/month**, plus materially more setup (task definitions, ECR, VPC networking, CloudFront+S3 static-site config). **App Runner** is a lighter-weight managed alternative but its cost is highly traffic-pattern-dependent (roughly $10-20/month if mostly idle with bursty traffic, up to ~$57/month if a small instance runs continuously active) — not quotable as one number without knowing real usage.

**Networking/ops baseline regardless of which option is chosen:**
- RDS in private subnets, no public accessibility.
- **AWS Systems Manager Session Manager instead of open SSH** — removes the need for an open port 22 entirely.
- RDS automated daily backups turned on immediately (or, for Lightsail, confirm the bundled 7-day PITR is active).
- Secrets (DB credentials, etc.) in **SSM Parameter Store (SecureString)**, fetched via the instance's IAM role — not hardcoded or committed.
- IAM instance role scoped narrowly to `s3:GetObject/PutObject/DeleteObject` on `arn:aws:s3:::<bucket>/shipments/*` — no static access keys, no broader grants.

---

## 5. PDF Storage

- One private bucket per environment, Block Public Access fully on, default encryption, **versioning enabled** (these are business records — protects against accidental overwrite/delete).
- Key naming: `shipments/{shipment_id}/{attachment_id}.pdf` — UUIDs only in the key; `original_filename` kept in Postgres for display.
- No public read, ever. Backend issues short-TTL (5-15 min) presigned `GetObject` URLs for downloads. This is treated as non-negotiable given the pricing/business-sensitive content of these documents, not a nice-to-have.

---

## 6. Feasibility, Constraints, and Rough Timeline

- Budget half a day to a day for initial AWS account hygiene: billing alerts, a dedicated IAM role (not root credentials), basic security-group review.
- Domain/DNS: need a domain (Route53 or existing registrar); Caddy's automatic Let's Encrypt (or EB's own nginx+certbot setup) handles the cert with near-zero config once DNS is pointed.
- **Single-instance EC2/EB is a conscious, accepted single point of failure at the compute layer** — RDS is separately managed and backed up regardless, and the EC2/EB instance itself should stay stateless and redeployable from a script in minutes. Revisit toward Option B if downtime tolerance changes.
- Rough effort (order-of-magnitude, depends heavily on developer familiarity with Go/React/AWS):
  - **MVP** (this plan's v1 scope): ~3-5 weeks part-time, or ~1.5-2 weeks full-time for an experienced developer.
  - **Hardened version** (real roles, container-level data, OCR, CI, monitoring): another 4-8+ weeks depending on Phase 2/3 scope.
- Pre-launch checklist: no public exposure on RDS/S3, security groups reviewed, no secrets in git history, HTTP→HTTPS redirect enforced, login gate exists even for v1.

---

## 7. Phased Rollout

**Phase 1 — MVP:** flat `shipments`+`attachments` schema; full CRUD + sort/filter/search/paginated list API; session-based login; React sortable/filterable table with create/edit drawer and attachment upload/download; EB single-instance + RDS + private S3 + SSM + Parameter Store. Explicitly out of scope: OCR, multi-role permissions, `containers` table, notifications, audit history.

**Phase 2 (once real usage validates the above):** promote `mills`/`destinations` to reference tables + typeahead if free-text drift is a real problem; add `containers` child table if per-container detail matters operationally; CSV export; basic audit/changelog table; multi-user roles (viewer vs. editor); presigned direct-to-S3 uploads if volume grows.

**Phase 3 (longer-term/stretch):** automated OCR/field extraction from uploaded BoLs (e.g., Textract or an LLM pipeline) with a human-review step before it populates the record — deserves its own design pass given varying carrier/mill document formats, not part of MVP; ETA-based notifications (email/Slack); SSO if the tool ever needs to serve the customs broker or clients directly; migrate to Fargate/App Runner if uptime/scale outgrows a single instance.

---

## Decisions (resolved 2026-09-10)

1. **Scale:** client runs **three warehouses**, shipment volume is meaningful ("a lot" — treat as low-thousands/year until a real number surfaces), but **concurrent users ≈ 2**. Confirms Elastic Beanstalk single-instance is comfortably sufficient — the constraint here is total data volume over time, not concurrency, and Postgres/S3 handle that fine at this scale.
2. **OCR/auto-extraction:** user wants documents **uploaded and retrieved quickly** — interpreted as the core attach/download PDF flow needing to be fast and reliable, not automated field-extraction from the PDF. **Automated OCR stays Phase 3.** If this interpretation is wrong and near-term OCR is actually wanted, that changes v1 scope materially — flag it if so.
3. **Container-level detail:** unresolved ("idk") — stays deferred to Phase 2 per the original default (aggregate fields only in v1).
4. **Hosting choice:** not specified — proceeding with **Elastic Beanstalk** (single-instance, Docker platform), the plan's primary recommendation.
5. **Domain/DNS:** a **new domain needs to be registered** — not blocking for local development; needed before the AWS deploy step.
6. **Status model:** unresolved ("idk") — stays as the original 4-state enum (`ordered`/`in_transit`/`arrived_port`/`delivered`) per the original default judgment call.

**Data model impact:** the three-warehouse detail changed the schema — see the revised `fulfillment_type`/`warehouse_name` fields in §1 above (was a single `port_or_warehouse` enum).

---

## Verification Plan

Since this is greenfield with no code yet, "testing" at this stage means validating the plan itself before committing engineering time:
1. Resolve the six open questions above with the user first — several (hosting choice, OCR timing, container-level detail) change what gets built in Phase 1.
2. Before writing application code, do a small infra spike: stand up the chosen hosting option (EB or Lightsail) with a "hello world" Go binary + RDS connection + one S3 upload/download round-trip, to surface any AWS-specific friction (especially the unverified Lightsail `pg_trgm` question) before the real schema and API are built on top of it.
3. Once Phase 1 is implemented, verify end-to-end against the two real sample BoLs already in hand (`BOL00000010900.pdf`, `BOL0000002.pdf`) — enter their data manually through the UI, attach the source PDF, and confirm sort/filter/search work correctly across every SRS-listed field.
