# TransitLog

A database and GUI for tracking plywood products in transit, built from Bill of Lading (BoL) data — replaces manual tracking with a searchable, sortable system covering order status, ETA, pricing, and the source shipping documents (BoLs/waybills) themselves.

## Status

Schema and shipments API built and tested; React UI in progress; attachments, login, PDF ingestion and AWS deployment not built yet. See [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) for how the system is structured and what's next.

## Reference material

[`docs/reference/`](docs/reference/) contains the source requirements spec and sample shipping documents used to derive the data model.

## Repo layout

| Directory | Contents | Docs |
|---|---|---|
| [`database/`](database/) | Postgres schema, migrations, seed data — independently owned; the schema is the contract with the API | [`database/README.md`](database/README.md) |
| [`backend/`](backend/) | Go API | [`backend/README.md`](backend/README.md) |
| [`frontend/`](frontend/) | Vite + React UI | [`frontend/README.md`](frontend/README.md) |
| `docs/` | Architecture plan and reference material | [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) |
