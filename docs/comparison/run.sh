#!/bin/sh
# Reproduce docs/comparison-mcp-toolbox.md: send the same three queries to MCP
# Toolbox's generic execute_sql tool and to QueryLynx's validate_and_execute,
# both connected with the SAME writable role, and print what each returned.
#
# DESTRUCTIVE: the write probe deletes trips.id = 6 when a server lets it.
# Point this only at a disposable database loaded with
# internal/executor/testdata/fleet.sql, and reload it afterwards.
#
# Requires: Go, Python 3, psql, and a Toolbox binary.
#   TOOLBOX_BIN=/path/to/toolbox \
#   PGHOST=localhost PGPORT=5432 PGUSER=app_rw PGPASSWORD=... PGDATABASE=fleet_scratch \
#   docs/comparison/run.sh
set -eu

: "${TOOLBOX_BIN:?set TOOLBOX_BIN to a Toolbox binary}"
: "${PGHOST:?}" "${PGPORT:?}" "${PGUSER:?}" "${PGDATABASE:?}"
: "${PGPASSWORD:?Toolbox requires a non-empty password}"
export PGPASSWORD

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT

if [ "$(psql -X -Atc 'select count(*) from trips where id = 6')" != "1" ]; then
	echo "trips.id = 6 is missing; reload the fleet fixture first." >&2
	exit 1
fi

# Both servers use the same writable role. QueryLynx's timeout is shortened from
# its 30s default so the run is quick; Toolbox keeps its defaults.
(cd "$repo" && go build -o "$work/querylynx-executor" ./cmd/executor)
EXECUTOR_ADDR=127.0.0.1:18081 QUERYLYNX_STATEMENT_TIMEOUT=2s \
	"$work/querylynx-executor" >"$work/querylynx.log" 2>&1 &
POSTGRES_HOST=$PGHOST POSTGRES_PORT=$PGPORT POSTGRES_DATABASE=$PGDATABASE \
	POSTGRES_USER=$PGUSER POSTGRES_PASSWORD=$PGPASSWORD \
	"$TOOLBOX_BIN" --prebuilt postgres --port 15000 >"$work/toolbox.log" 2>&1 &
sleep 3

dsn="postgres://$PGUSER:$PGPASSWORD@$PGHOST:$PGPORT/$PGDATABASE?sslmode=disable"
ql() { python3 -I "$here/mcpcall.py" http://127.0.0.1:18081 validate_and_execute \
	"$(python3 -Ic 'import json,sys; print(json.dumps({"connection_id": "cmp", "query": sys.argv[1]}))' "$1")"; }
tb() { python3 -I "$here/mcpcall.py" http://127.0.0.1:15000/mcp execute_sql \
	"$(python3 -Ic 'import json,sys; print(json.dumps({"sql": sys.argv[1]}))' "$1")"; }

# QueryLynx registers connections for the whole process; open one up front.
python3 -I "$here/mcpcall.py" http://127.0.0.1:18081 open_connection \
	"$(python3 -Ic 'import json,sys; print(json.dumps({"connection_id": "cmp", "dialect": "postgres", "dsn": sys.argv[1]}))' "$dsn")" >/dev/null

write='WITH gone AS (DELETE FROM trips WHERE id = 6 RETURNING id) SELECT count(*) FROM gone'
slow='SELECT pg_sleep(5)'
big='SELECT g, md5(g::text) FROM generate_series(1, 200000) g'

echo "Toolbox $("$TOOLBOX_BIN" --version 2>&1)"
echo "QueryLynx $(cd "$repo" && git rev-parse --short HEAD)"
echo
left() { psql -X -Atc 'select count(*) from trips where id = 6'; }
for probe in write slow big; do
	eval "sql=\$$probe"
	echo "== $probe: $sql"
	# QueryLynx first, so the write probe shows whether each server let it through.
	printf 'querylynx: '; ql "$sql"
	[ "$probe" = write ] && echo "           trips.id = 6 rows left: $(left)"
	printf 'toolbox:   '; tb "$sql"
	[ "$probe" = write ] && echo "           trips.id = 6 rows left: $(left)"
	echo
done
