.DEFAULT_GOAL := help
DEV_COMPOSE = docker compose -f docker-compose.yml -f docker-compose.dev.yml

.PHONY: help dev-db dev-server dev-web sqlc migrate test lint build up down logs user-add

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'

dev-db: ## Start only Postgres, published on 127.0.0.1:5432
	@test -f .env || cp .env.example .env
	$(DEV_COMPOSE) up -d --wait postgres

dev-server: ## Run the Go server locally (console logs, blob root ./.devdata)
	mkdir -p .devdata && touch .devdata/.cubby-volume
	cd server && \
	CUBBY_DATABASE_HOST=127.0.0.1 \
	CUBBY_DATABASE_PASSWORD=$$(grep '^CUBBY_DATABASE_PASSWORD=' ../.env | cut -d= -f2-) \
	CUBBY_LOG_FORMAT=console \
	CUBBY_LOG_LEVEL=debug \
	CUBBY_BLOB_ROOT=$(CURDIR)/.devdata \
	CUBBY_SERVER_PUBLIC_ORIGIN=http://localhost:5173 \
	go run ./cmd/cubby serve --config ../config.example.yaml

dev-web: ## Run the Vite dev server
	cd web && npm run dev

sqlc: ## Regenerate sqlc code
	cd server && sqlc generate

migrate: ## Run DB migrations (docker)
	docker compose run --rm migrate

test: ## Run Go and web tests
	cd server && go test ./...
	cd web && npx vitest run

lint: ## go vet
	cd server && go vet ./...

build: ## Build docker images
	docker compose build

up: ## Build and start everything
	docker compose up -d --build

down: ## Stop everything
	docker compose down

logs: ## Tail logs
	docker compose logs -f --tail=100

user-add: ## Add a user: make user-add NAME=nick [ADMIN=1]
	@test -n "$(NAME)" || (echo "usage: make user-add NAME=<name> [ADMIN=1]"; exit 1)
	docker compose exec server cubby user add $(NAME) $(if $(ADMIN),--admin)
