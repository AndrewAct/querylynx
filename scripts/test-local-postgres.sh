#!/usr/bin/env bash
# Runs `make test-postgres` against a throwaway PostgreSQL server that holds all
# fixtures. It never touches an existing server or .env, and removes everything
# when it ends.
#
#   PG_BIN  directory with initdb, pg_ctl, and psql (default: the one on PATH)
#   PORT    port for the throwaway server (default: 55433)
set -euo pipefail

cd "$(dirname "$0")/.."

PG_BIN="${PG_BIN:-$(dirname "$(command -v initdb || echo /missing/initdb)")}"
PORT="${PORT:-55433}"
FIXTURES=internal/executor/testdata
PASSWORD=throwaway # the server listens on 127.0.0.1 only and is deleted below

if [ ! -x "$PG_BIN/initdb" ]; then
    echo "initdb not found; set PG_BIN, e.g. PG_BIN=/Library/PostgreSQL/17/bin" >&2
    exit 1
fi

work_dir="$(mktemp -d)"

stop_and_remove() {
    "$PG_BIN/pg_ctl" -D "$work_dir/data" -m immediate stop >/dev/null 2>&1 || true
    rm -rf "$work_dir"
}
trap stop_and_remove EXIT

start_server() {
    # Password authentication, because the tests check that a wrong password fails.
    printf '%s\n' "$PASSWORD" > "$work_dir/password"
    "$PG_BIN/initdb" -D "$work_dir/data" -U postgres -A scram-sha-256 \
        --pwfile="$work_dir/password" >/dev/null
    "$PG_BIN/pg_ctl" -D "$work_dir/data" -l "$work_dir/server.log" -w \
        -o "-p $PORT -c listen_addresses=127.0.0.1 -c unix_socket_directories=" \
        start >/dev/null
}

dsn() { # role, database
    echo "postgres://$1:$PASSWORD@127.0.0.1:$PORT/$2?sslmode=disable"
}

run_sql() { # database, psql arguments...
    local database="$1"
    shift
    "$PG_BIN/psql" "$(dsn postgres "$database")" -X -q -v ON_ERROR_STOP=1 "$@"
}

load_database() { # database, reader role, fixture files...
    local database="$1" reader="$2" fixture
    shift 2
    run_sql postgres -c "create database $database"
    for fixture in "$@"; do
        run_sql "$database" -f "$FIXTURES/$fixture"
    done
    run_sql "$database" -c "alter role $reader password '$PASSWORD'"
}

start_server
load_database querylynx_test querylynx_test_ro fleet.sql
load_database querylynx_shop querylynx_shop_ro shop.sql
load_database querylynx_store querylynx_store_ro store.sql ads.sql

echo "server: $(run_sql postgres -At -c 'show server_version')"

export QUERYLYNX_TEST_DSN="$(dsn querylynx_test_ro querylynx_test)"
export QUERYLYNX_TEST_WRITER_DSN="$(dsn postgres querylynx_test)"
export QUERYLYNX_SHOP_TEST_DSN="$(dsn querylynx_shop_ro querylynx_shop)"
export QUERYLYNX_STORE_TEST_DSN="$(dsn querylynx_store_ro querylynx_store)"
make test-postgres
