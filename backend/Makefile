.PHONY: run build test test-integration lint db-up db-down

# Local dev Postgres (see ../database). Integration tests create and drop
# their own schemas in it, so dev data in the public schema is untouched.
TEST_DATABASE_URL ?= postgres://transitlog:transitlog@localhost:5432/transitlog?sslmode=disable

run:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

# Unit tests only; integration tests skip without TEST_DATABASE_URL.
test:
	go test ./...

# Unit + integration tests against the local Docker Postgres.
test-integration:
	$(MAKE) -C ../database up
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -count=1 ./...

lint:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...

# The database is owned separately — see ../database/README.md.
db-up:
	$(MAKE) -C ../database up migrate-up seed

db-down:
	$(MAKE) -C ../database down
