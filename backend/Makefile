.PHONY: run build test db-up db-down

run:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	go test ./...

# The database is owned separately — see ../database/README.md.
db-up:
	$(MAKE) -C ../database up migrate-up seed

db-down:
	$(MAKE) -C ../database down
