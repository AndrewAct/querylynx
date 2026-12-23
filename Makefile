# QueryLynx Makefile

.PHONY: build binary check supabase-setup lint vet test test-postgres fmt tidy

build:
	go build ./...

# The single binary: querylynx mcp | serve | doctor | ask.
binary:
	go build -o bin/querylynx ./cmd/querylynx

check: build vet test

test:
	go test ./...

test-postgres:
	@test -n "$$QUERYLYNX_TEST_DSN" || { echo "Set QUERYLYNX_TEST_DSN to the read-only fleet fixture connection."; exit 1; }
	@test -n "$$QUERYLYNX_SHOP_TEST_DSN" || echo "QUERYLYNX_SHOP_TEST_DSN is unset: skipping the repair-shop and two-database tests."
	@test -n "$$QUERYLYNX_STORE_TEST_DSN" || echo "QUERYLYNX_STORE_TEST_DSN is unset: skipping the store and advertising tests."
	go test -count=1 -v -run '^TestPostgres' ./cmd/querylynx ./internal/executor ./internal/connector/postgres

# Apply the Tesla demo schema + seed + read-only role to Supabase/Postgres.
# Use an owner/superuser connection string (direct port 5432):
#   make supabase-setup SUPABASE_DB_URL="postgresql://postgres:...@db.<ref>.supabase.co:5432/postgres"
supabase-setup:
	@test -n "$(SUPABASE_DB_URL)" || { echo "set SUPABASE_DB_URL=postgresql://postgres:...@host:5432/postgres"; exit 1; }
	psql "$(SUPABASE_DB_URL)" -f deploy/supabase/setup.sql

lint:
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; using go vet"; go vet ./...; fi

vet:
	go vet ./...

fmt:
	gofmt -w .

tidy:
	go mod tidy
