# TransitLog Database

Owns the Postgres schema: tables, indexes, constraints, migrations, and dev seed data. **No Go or Node required** — just Docker and `make`.

The schema is the contract between this directory and `../backend`. See [`../docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md) §1 for the design rationale behind the current tables.

## Ownership boundary

| Owned here (database) | Owned by `../backend` (API) |
|---|---|
| Tables, columns, types, constraints | The SQL queries in `backend/internal/store/` |
| Indexes (incl. the `pg_trgm` search index) | Go structs in `backend/internal/domain/` |
| Migrations (`migrations/`) | Request validation, auth, S3 |
| Seed data (`seed/`) | |

The backend queries tables directly. That means **the schema is a public interface**: a rename or type change here breaks the API even though no Go file changed.

## Rules for schema changes

1. **Never edit an existing migration** once it's merged. Add a new one.
2. **Additive changes are safe** (new nullable column, new table, new index). Notify the backend owner anyway.
3. **Breaking changes** (rename/drop a column, change a type, tighten a constraint) need a PR that also updates the backend queries/structs, reviewed by the backend owner. Prefer a two-step rollout: add the new column → backend switches → drop the old one in a later migration.
4. Every migration needs a working `.down.sql`. `make check` (and CI) verifies up → down → up on a clean database.
5. Update [`../docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md) §1 if you change the data model's meaning, not just its shape.

### Currently load-bearing for the backend

These are the parts the API depends on most tightly — change with care:

- `shipments` and `packages` column names/types (scanned positionally in `backend/internal/store/` — see ARCHITECTURE.md §5 for everything that must change with them)
- `status` and `fulfillment_type` CHECK values (mirrored as Go enums in `backend/internal/domain/shipment.go`)
- Constraint names `shipments_container_number_key`, `packages_shipment_id_pack_number_key`, `packages_shipment_id_fkey`, `document_shipments_shipment_id_fkey`, `document_shipments_document_id_fkey` — matched in `backend/internal/store/errors.go` to return 409/404
- `documents.sha256` being unique — upload deduplication relies on `ON CONFLICT (sha256)`
- `bol_number` is deliberately **not** unique (one BoL covers several containers)
- `idx_shipments_search` and `idx_packages_search` — the free-text search expressions (mirrored verbatim as `searchExpr` / `packageSearchExpr` in `backend/internal/store/list.go`; `TestSearchUsesTrigramIndex` fails if they drift)
- `shipments_set_updated_at` / `packages_set_updated_at` triggers — the backend relies on them to maintain `updated_at` (shipment and pack ETags depend on it)
- `order_date`/`eta` being `date` (not `timestamptz`)

## Commands

Run from this directory. Requires Docker.

| Command | What it does |
|---|---|
| `make up` | Start local Postgres (waits until healthy) |
| `make migrate-up` | Apply all pending migrations |
| `make migrate-down` | Revert exactly one migration |
| `make migrate-version` | Show the current migration version |
| `make migrate-new name=add_containers_table` | Create the next numbered `.up.sql`/`.down.sql` pair |
| `make seed` | Load dev sample data (made up: 5 containers on 3 BoLs, with packs); idempotent |
| `make reset` | Wipe the local DB volume, then up + migrate + seed |
| `make psql` | Open a psql shell |
| `make check` | Clean-DB round trip: up → down all → up → seed. Run before opening a PR |
| `make down` | Stop Postgres (data kept in the Docker volume) |

Local connection string: `postgres://transitlog:transitlog@localhost:5432/transitlog?sslmode=disable`

## Layout

```
migrations/       golang-migrate files: NNNN_name.up.sql / NNNN_name.down.sql
seed/dev_seed.sql dev-only sample data — never run against production
docker-compose.yml  local Postgres + one-shot `migrate` tool container
Makefile
```

## Production

Migrations are **not** applied by the API on startup. They run as an explicit deploy step (the same `migrate/migrate` image, pointed at RDS) *before* the new API version starts. The deployment pipeline isn't built yet — see ARCHITECTURE.md §4/§6.
