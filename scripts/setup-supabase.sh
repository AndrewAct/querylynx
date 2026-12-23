#!/usr/bin/env bash
# Loads the fixtures into an empty Supabase project and saves the read-only
# connection strings in .env. Run it once per project: it stops at the first
# object that already exists and never drops anything.
#
# Needs in .env: QUERYLYNX_SUPABASE_SEED_DSN, the Session pooler URI (port 5432)
# with the password of the postgres role.
#
#   PG_BIN  directory with psql (default: the one on PATH)
set -euo pipefail

cd "$(dirname "$0")/.."

PSQL="${PG_BIN:+$PG_BIN/}psql"
FIXTURES=internal/executor/testdata

set -a
. ./.env
set +a
: "${QUERYLYNX_SUPABASE_SEED_DSN:?set QUERYLYNX_SUPABASE_SEED_DSN in .env first}"

if grep -q '^QUERYLYNX_SUPABASE_TEST_DSN=' .env; then
    echo "QUERYLYNX_SUPABASE_TEST_DSN is already in .env; the project is set up." >&2
    exit 1
fi

# postgresql://postgres.<project>:<password>@<host>:5432/postgres
owner_and_password="${QUERYLYNX_SUPABASE_SEED_DSN#*://}"
owner_and_password="${owner_and_password%@*}"
host="${QUERYLYNX_SUPABASE_SEED_DSN##*@}"
host="${host%%:*}"
owner="${owner_and_password%%:*}"
project="${owner#*.}"

owner_dsn() { # database
    echo "postgresql://$owner_and_password@$host:5432/$1?sslmode=require"
}

run_sql() { # database, psql arguments...
    local database="$1"
    shift
    "$PSQL" "$(owner_dsn "$database")" -X -q -v ON_ERROR_STOP=1 "$@"
}

# Gives the reader a random password and saves its connection string in .env.
save_reader() { # variable, role, database
    local password
    password="$(openssl rand -hex 24)"
    printf "alter role %s password '%s';\n" "$2" "$password" | run_sql "$3"
    printf "%s='%s'\n" "$1" \
        "postgresql://$2.$project:$password@$host:5432/$3?sslmode=require" >> .env
}

run_sql postgres -c 'create database querylynx_test' -c 'create database querylynx_shop'
run_sql querylynx_test -f "$FIXTURES/fleet.sql"
run_sql querylynx_shop -f "$FIXTURES/shop.sql"

# The store goes where a Supabase user's own tables are: public in the postgres
# database. Supabase grants new tables there to its web API roles; take that back.
run_sql postgres -f "$FIXTURES/store.sql" -f "$FIXTURES/ads.sql"
run_sql postgres -c 'revoke all on all tables in schema public from anon, authenticated, service_role'

printf '\n# Read-only Supabase connections, written by scripts/setup-supabase.sh.\n' >> .env
save_reader QUERYLYNX_SUPABASE_TEST_DSN querylynx_test_ro querylynx_test
save_reader QUERYLYNX_SUPABASE_SHOP_TEST_DSN querylynx_shop_ro querylynx_shop
save_reader QUERYLYNX_SUPABASE_STORE_TEST_DSN querylynx_store_ro postgres
echo "loaded; read-only connection strings are in .env"
