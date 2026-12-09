#!/bin/sh
# Reproduce docs/comparison-mcp-toolbox.md.
#
# Sends the same three queries to two MCP servers and prints what each returned:
#
#   QueryLynx   validate_and_execute
#   Toolbox     execute_sql (its prebuilt postgres configuration)
#
# Both servers connect as the SAME writable role, given by the PG* variables.
#
# DESTRUCTIVE: the write probe deletes trips.id = 6 when a server lets it.
# Point this only at a disposable database loaded with
# internal/executor/testdata/fleet.sql, and reload the fixture afterwards.
#
# Requires Go, Python 3, psql, and a Toolbox binary:
#
#   TOOLBOX_BIN=/path/to/toolbox \
#   PGHOST=localhost PGPORT=5432 PGDATABASE=fleet_scratch \
#   PGUSER=app_rw PGPASSWORD=... \
#   docs/comparison/run.sh
set -eu

: "${TOOLBOX_BIN:?set TOOLBOX_BIN to a Toolbox binary}"
: "${PGHOST:?}" "${PGPORT:?}" "${PGDATABASE:?}" "${PGUSER:?}"
: "${PGPASSWORD:?Toolbox requires a non-empty password}"
export PGPASSWORD

QUERYLYNX_ADDR=127.0.0.1:18081
TOOLBOX_PORT=15000

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT

# The write probe tries to delete this row: 1 copy before, and still 1
# afterwards if the server refused the write.
rows_left() {
	psql -X -Atc 'select count(*) from trips where id = 6'
}

if [ "$(rows_left)" != 1 ]; then
	echo "trips.id = 6 is missing; reload the fleet fixture first." >&2
	exit 1
fi


# QueryLynx --------------------------------------------------------------------
#
# One named connection. Its connection string carries no password: the
# Postgres driver reads PGPASSWORD from the environment. The statement timeout
# is lowered from its 30s default so the slow probe finishes quickly.

(cd "$repo" && go build -o "$work/querylynx" ./cmd/querylynx)

cat >"$work/querylynx.json" <<EOF
{
  "connections": {
    "cmp": {
      "dsn": "postgres://$PGUSER@$PGHOST:$PGPORT/$PGDATABASE?sslmode=disable"
    }
  }
}
EOF

QUERYLYNX_STATEMENT_TIMEOUT=2s \
	"$work/querylynx" serve \
	--config "$work/querylynx.json" \
	--addr "$QUERYLYNX_ADDR" \
	>"$work/querylynx.log" 2>&1 &


# Toolbox ----------------------------------------------------------------------
#
# Its prebuilt postgres configuration reads POSTGRES_* variables. Everything
# else stays at Toolbox's defaults.

POSTGRES_HOST=$PGHOST \
POSTGRES_PORT=$PGPORT \
POSTGRES_DATABASE=$PGDATABASE \
POSTGRES_USER=$PGUSER \
POSTGRES_PASSWORD=$PGPASSWORD \
	"$TOOLBOX_BIN" --prebuilt postgres --port "$TOOLBOX_PORT" \
	>"$work/toolbox.log" 2>&1 &

sleep 3 # give both servers time to start listening


# Probes -----------------------------------------------------------------------

ask_querylynx() {
	python3 -I "$here/mcpcall.py" "http://$QUERYLYNX_ADDR" \
		validate_and_execute connection=cmp query="$1"
}

ask_toolbox() {
	python3 -I "$here/mcpcall.py" "http://127.0.0.1:$TOOLBOX_PORT/mcp" \
		execute_sql sql="$1"
}

# probe NAME SQL: send SQL to both servers. QueryLynx goes first, so the write
# probe shows which server let the delete through.
probe() {
	name=$1
	sql=$2

	echo "== $name: $sql"

	printf 'querylynx: '
	ask_querylynx "$sql"
	if [ "$name" = write ]; then
		echo "           trips.id = 6 rows left: $(rows_left)"
	fi

	printf 'toolbox:   '
	ask_toolbox "$sql"
	if [ "$name" = write ]; then
		echo "           trips.id = 6 rows left: $(rows_left)"
	fi

	echo
}

echo "Toolbox $("$TOOLBOX_BIN" --version 2>&1)"
echo "QueryLynx $(cd "$repo" && git rev-parse --short HEAD)"
echo

probe write 'WITH gone AS (DELETE FROM trips WHERE id = 6 RETURNING id) SELECT count(*) FROM gone'
probe slow  'SELECT pg_sleep(5)'
probe big   'SELECT g, md5(g::text) FROM generate_series(1, 200000) g'
