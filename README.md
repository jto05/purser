# TransitLog

A database and GUI for tracking plywood products in transit, built from Bill of Lading (BoL) data — replaces manual tracking with a searchable, sortable system covering order status, ETA, pricing, and the source shipping documents (BoLs/waybills) themselves.

## Status

Pre-implementation. See [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) for the full architecture and project plan (Go backend, React frontend, AWS hosting).

## Reference material

[`docs/reference/`](docs/reference/) contains the source requirements spec and sample shipping documents used to derive the data model.

## Repo layout

| Directory | Contents | Docs |
|---|---|---|
| [`database/`](database/) | Postgres schema, migrations, seed data — independently owned; the schema is the contract with the API | [`database/README.md`](database/README.md) |
| [`backend/`](backend/) | Go API | [`backend/README.md`](backend/README.md) |
| `docs/` | Architecture plan and reference material | [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) |
