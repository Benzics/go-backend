-include .env
export

.PHONY: run build test test-integration migrate-up migrate-down seed-admin up down logs fmt vet

run:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api
	go build -o bin/migrate ./cmd/migrate
	go build -o bin/seed-admin ./cmd/seed-admin

test:
	go test ./...

# Requires the pgsql container (make up) and TEST_DATABASE_URL.
test-integration:
	go test -count=1 ./...

migrate-up:
	go run ./cmd/migrate up

migrate-down:
	go run ./cmd/migrate down

# Usage: make seed-admin NAME="Jane Admin" EMAIL=admin@munchdash.com PASSWORD=secret123
seed-admin:
	go run ./cmd/seed-admin -name "$(NAME)" -email "$(EMAIL)" -password "$(PASSWORD)"

up:
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f app

fmt:
	gofmt -w .

vet:
	go vet ./...
