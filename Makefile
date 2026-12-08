.PHONY: infra-up infra-down migrate build test lint

SERVICES := duplicate-detector event-manager merge-worker fact-checker editor formatter publisher analytics memory-manager admin-bot api-gateway ai-orchestrator newsroom-mcp source-registry

MIGRATIONS_DIR = migrations
POSTGRES_DSN ?= postgres://newsroom:changeme@localhost:5432/newsroom?sslmode=disable

infra-up:
	docker compose -f deployments/docker-compose.yml --env-file deployments/.env.example up -d postgres redis nats

infra-down:
	docker compose -f deployments/docker-compose.yml down

migrate:
	go run github.com/pressly/goose/v3/cmd/goose@v3.24.1 -dir $(MIGRATIONS_DIR) postgres "$(POSTGRES_DSN)" up

build:
	@for svc in $(SERVICES); do \
		echo "Building $$svc..."; \
		go build -o bin/$$svc ./cmd/$$svc; \
	done

test:
	go test ./...

lint:
	golangci-lint run ./...

compose-up:
	docker compose -f deployments/docker-compose.yml --env-file deployments/.env.example up -d --build

compose-down:
	docker compose -f deployments/docker-compose.yml down

ci-test:
	go test -race -count=1 ./...

ci-build:
	bash scripts/ci/build-go.sh

ci-docker:
	bash scripts/ci/docker-build.sh
