# Production-like local stack: the production images plus local stand-ins
# for RDS and S3. See docs/ARCHITECTURE.md §8. Day-to-day development still
# uses `make db-up` + `make run` in backend/.

# The API has no login yet, so the local site is reachable only from this
# machine. Override with `make prod-up WEB_BIND_ADDRESS=0.0.0.0`.
export WEB_BIND_ADDRESS ?= 127.0.0.1

COMPOSE = docker compose --env-file .env.prod -f docker-compose.yml -f docker-compose.local.yml

.PHONY: prod-up prod-down prod-reset prod-logs prod-ps prod-seed prod-psql

.env.prod:
	cp .env.prod.example .env.prod

# Build images, run migrations, start everything, wait until healthy.
prod-up: .env.prod
	$(COMPOSE) up -d --build --wait
	@echo "TransitLog is up at https://localhost"

prod-down:
	$(COMPOSE) down

# Also deletes the database, stored files and Caddy certificates.
prod-reset:
	$(COMPOSE) down -v

prod-logs:
	$(COMPOSE) logs -f --tail=100

prod-ps:
	$(COMPOSE) ps -a

# Load the dev sample data (never do this on AWS).
prod-seed:
	$(COMPOSE) exec -T postgres psql -v ON_ERROR_STOP=1 -U transitlog -d transitlog < database/seed/dev_seed.sql

prod-psql:
	$(COMPOSE) exec postgres psql -U transitlog -d transitlog
