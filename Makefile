VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: help run build test test-integration lint fmt tidy migrate-up migrate-status migrate-new db-up db-down db-logs up down logs

DB_COMPOSE := docker compose -f deploy/postgres/docker-compose.yml --env-file deploy/postgres/.env

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-16s %s\n", $$1, $$2}'

run: ## Run the API locally (reads .env)
	set -a; . ./.env; set +a; go run ./cmd/api serve

build: ## Build the binary into ./bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/api ./cmd/api

test: ## Run unit tests (Postgres tests are skipped)
	go test -race ./...

test-integration: ## Run all tests incl. Postgres ones (needs `make db-up`)
	set -a; . deploy/postgres/.env; set +a; \
	TEST_DATABASE_URL="postgres://$$POSTGRES_USER:$$POSTGRES_PASSWORD@localhost:$${POSTGRES_PORT:-5432}/$$POSTGRES_DB?sslmode=disable" \
	go test -race -count=1 ./...

lint: ## Run golangci-lint
	golangci-lint run

fmt: ## Format the code
	gofmt -s -w .

tidy: ## Tidy go.mod/go.sum
	go mod tidy

migrate-up: ## Apply migrations against the DB in .env
	set -a; . ./.env; set +a; go run ./cmd/api migrate up

migrate-status: ## Show migration status
	set -a; . ./.env; set +a; go run ./cmd/api migrate status

migrate-new: ## Create a migration: make migrate-new name=add_something
	go run ./cmd/api migrate create $(name)

db-up: ## Start the standalone Postgres (deploy/postgres)
	$(DB_COMPOSE) up -d --wait

db-down: ## Stop the standalone Postgres (data is kept)
	$(DB_COMPOSE) down

db-logs: ## Tail Postgres logs
	$(DB_COMPOSE) logs -f

up: ## Start the API stack (needs `make db-up` first)
	VERSION=$(VERSION) docker compose up --build -d

down: ## Stop the API stack (Postgres keeps running)
	docker compose down

logs: ## Tail API logs
	docker compose logs -f api
