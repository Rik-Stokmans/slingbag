# Makefile voor de Go-API. Vereist Go 1.26; voor databasetests de PostgreSQL-binaries
# (initdb, pg_ctl, postgres) in PATH, PG_BIN of /opt/homebrew/bin.

GO ?= go
VECTORS := ../../docs/protocol-testvectors.json

.PHONY: test test-db vet fmt run testvectors check-vectors build tidy

## test: go vet en alle tests (databasetests slaan over als PostgreSQL ontbreekt)
test: vet
	$(GO) test ./...

## test-db: zoals test, maar falen in plaats van overslaan als PostgreSQL ontbreekt (CI)
test-db: vet
	TESTDB_REQUIRED=1 $(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w .

## run: API lokaal in dev-modus. Zet DATABASE_URL (app-rol) en MIGRATE_DATABASE_URL (eigenaar).
run:
	API_ENV=$${API_ENV:-dev} LOG_FORMAT=$${LOG_FORMAT:-text} $(GO) run ./cmd/api

## testvectors: docs/protocol-testvectors.json opnieuw maken
testvectors:
	$(GO) run ./cmd/testvectors -o $(VECTORS)

## check-vectors: controleer dat de testvectoren actueel zijn
check-vectors:
	$(GO) test ./internal/signing -run 'TestVectors' -count=1

build:
	$(GO) build -o bin/api ./cmd/api

tidy:
	$(GO) mod tidy
