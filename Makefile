.PHONY: build test test-db lint fmt run migrate compose-up compose-down collector-test

DB_URL ?= postgres://newsroom@localhost:55432/newsroom_test?sslmode=disable&host=/tmp
COMPOSE = docker compose -f deployments/docker-compose.yml --env-file deployments/.env

build:
	go build -o bin/newsroom ./cmd/newsroom

test:
	go test -race -count=1 ./...

# Integration tests against a real Postgres with pgvector.
test-db:
	TEST_DATABASE_URL="$(DB_URL)" go test -race -count=1 ./...

lint:
	golangci-lint run ./...

fmt:
	gofmt -w cmd internal

collector-test:
	cd services/telethon-collector && python -m unittest discover -s tests -v

migrate:
	go run ./cmd/newsroom migrate up

compose-up:
	$(COMPOSE) up -d --build

compose-down:
	$(COMPOSE) down
