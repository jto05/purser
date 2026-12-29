---
paths:
  - "**/*_test.go"
---

# Testing (Go)

- Verify behavior through the public surface (HTTP handlers, store methods), not internals.
- Scenario-style tests are the norm here: one `TestX` walks a flow step by step with `t.Fatalf` on each check. Keep that style; use table tests for pure functions.
- Integration tests use a real Postgres via `testdb` and skip when `TEST_DATABASE_URL` is unset. Don't mock the store; fake only at S3/network boundaries (see `fakeFiles` in httpapi).
- Run one package: `go test ./internal/<pkg> -run TestName`. With DB: `make test-integration`.
- Flaky test? Fix it or delete it. Never retry to make it pass.
