# Convenience targets. Everything here also works as a plain command; nothing
# in the project depends on make being installed.

DB_URL      ?= postgres://marketplace:marketplace@127.0.0.1:5433/marketplace?sslmode=disable
TEST_DB_URL ?= postgres://marketplace:marketplace@127.0.0.1:5433/marketplace_test?sslmode=disable
export DATABASE_URL = $(DB_URL)
export SECRET_ENC_KEY ?= demo-only-32-byte-key-change-me!

.PHONY: up down migrate seed api mockpay web testdb test verify fmt

## up: start everything in containers (the intended one-command start)
up:
	docker compose up --build

down:
	docker compose down -v

migrate:
	go run ./cmd/migrate -dir db/migrations

seed:
	go run ./cmd/seed

api:
	go run ./cmd/api

mockpay:
	go run ./cmd/mockpay

web:
	cd web && npm install && npm run dev

## testdb: create the separate database the integration tests truncate
testdb:
	createdb -h 127.0.0.1 -p 5433 -U marketplace marketplace_test || true
	TEST_DATABASE_URL="$(TEST_DB_URL)" DATABASE_URL="$(TEST_DB_URL)" go run ./cmd/migrate -dir db/migrations

## test: unit tests plus the database-backed integration tests
test:
	TEST_DATABASE_URL="$(TEST_DB_URL)" go test ./... -count=1

## verify: check each Must guarantee against a running system
verify:
	go run ./cmd/verify

fmt:
	gofmt -w .
	go vet ./...
