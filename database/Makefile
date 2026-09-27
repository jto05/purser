COMPOSE = docker compose
MIGRATE = $(COMPOSE) run --rm migrate

.PHONY: up down reset migrate-up migrate-down migrate-version migrate-new seed psql check

up:
	$(COMPOSE) up -d --wait postgres

down:
	$(COMPOSE) down

# Destroys the local volume and rebuilds schema + seed from scratch.
reset:
	$(COMPOSE) down -v
	$(MAKE) up migrate-up seed

migrate-up: up
	$(MIGRATE) up

# Reverts exactly one migration.
migrate-down: up
	$(MIGRATE) down 1

migrate-version: up
	$(MIGRATE) version

# Usage: make migrate-new name=add_containers_table
migrate-new:
	@test -n "$(name)" || (echo "usage: make migrate-new name=<snake_case_name>" && exit 1)
	@n=$$(printf "%04d" $$(( $$(ls migrations/*.up.sql 2>/dev/null | wc -l) + 1 ))); \
	touch migrations/$${n}_$(name).up.sql migrations/$${n}_$(name).down.sql; \
	echo "created migrations/$${n}_$(name).{up,down}.sql"

seed: up
	$(COMPOSE) exec -T postgres psql -v ON_ERROR_STOP=1 -U transitlog -d transitlog < seed/dev_seed.sql

psql: up
	$(COMPOSE) exec postgres psql -U transitlog -d transitlog

# Migration round-trip on a clean database: up -> down (all the way) -> up.
# Same check CI runs.
check:
	$(COMPOSE) down -v
	$(MAKE) up
	$(MIGRATE) up
	$(MIGRATE) down -all
	$(MIGRATE) up
	$(MAKE) seed
	$(COMPOSE) down -v
