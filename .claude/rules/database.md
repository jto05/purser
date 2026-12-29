---
paths:
  - "database/migrations/**"
  - "database/seed/**"
---

# Database Migrations

- **Never modify an existing migration.** Always create a new migration for changes. Existing migrations may have already run in production.
- Every migration must be reversible. Implement both up/forward and down/rollback.
- Test migrations in both directions before committing.
- Migrations are golang-migrate files `NNNN_name.{up,down}.sql`; create them with `cd database && make migrate-new name=<snake_case>`.
- Never seed production data in migration files. Use dedicated seed files.
- Never drop columns or tables without first confirming the data is no longer needed.
