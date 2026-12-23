package executor_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"querylynx/internal/connector"
	"querylynx/internal/executorclient"
	"querylynx/internal/schema"
)

func TestPostgresFleet(t *testing.T) {
	dsn := os.Getenv("QUERYLYNX_TEST_DSN")
	if dsn == "" {
		t.Skip("QUERYLYNX_TEST_DSN is unset; see the README quickstart")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := dialExecutor(ctx, t, connector.ExecutionPolicy{})

	discovered, err := client.Introspect(ctx, connID)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int64, len(discovered.Tables))
	for _, table := range discovered.Tables {
		counts[table.Name] = rowCount(t, table)
	}
	wantCounts := map[string]int64{"vehicles": 4, "charging_sessions": 5, "trips": 6}
	if !reflect.DeepEqual(counts, wantCounts) {
		t.Fatalf("discovered table counts %v, want %v", counts, wantCounts)
	}

	// Catalog comments must reach the MCP client: status and energy_used are
	// uninterpretable without them.
	descriptions := map[string]string{}
	for _, table := range discovered.Tables {
		descriptions[table.Name] = table.Description
		for _, column := range table.Columns {
			descriptions[table.Name+"."+column.Name] = column.Description
		}
	}
	for key, want := range map[string]string{
		"vehicles":          "Vehicles registered to the fleet, including retired ones.",
		"vehicles.status":   "Operational status code: 1 = in service, 2 = in maintenance, 3 = retired.",
		"trips.energy_used": "Battery energy consumed during the trip, in watt-hours (Wh); divide by 1000 for kWh.",
		"vehicles.id":       "",
	} {
		if got := descriptions[key]; got != want {
			t.Errorf("description of %s = %q, want %q", key, got, want)
		}
	}

	// The fixture's reader has only SELECT, the role foreign keys must reach.
	foreignKeys := map[string][]schema.ForeignKey{}
	for _, table := range discovered.Tables {
		if table.ForeignKeys != nil {
			foreignKeys[table.Name] = table.ForeignKeys
		}
	}
	toVehicle := []schema.ForeignKey{{Column: "vehicle_id", RefTable: "vehicles", RefColumn: "id"}}
	wantForeignKeys := map[string][]schema.ForeignKey{"charging_sessions": toVehicle, "trips": toVehicle}
	if !reflect.DeepEqual(foreignKeys, wantForeignKeys) {
		t.Errorf("foreign keys %v, want %v", foreignKeys, wantForeignKeys)
	}

	checkReferenceQueries(ctx, t, client, connID, []referenceQuery{
		{
			name:    "vehicles per model",
			query:   `SELECT model, count(*) AS vehicles FROM vehicles GROUP BY model ORDER BY model`,
			columns: []string{"model", "vehicles"},
			rows:    `[["model_3",2],["model_s",1],["model_y",1]]`,
		},
		{
			name: "vehicle with most kWh added",
			query: `SELECT v.vin, sum(c.kwh_added) AS total_kwh
				FROM vehicles v JOIN charging_sessions c ON c.vehicle_id = v.id
				GROUP BY v.vin ORDER BY total_kwh DESC LIMIT 1`,
			columns: []string{"vin", "total_kwh"},
			rows:    `[["FLEET-01",65]]`,
		},
		{
			name: "charging cost by location type",
			query: `SELECT location_type, sum(cost_usd) AS total_usd
				FROM charging_sessions GROUP BY location_type ORDER BY location_type`,
			columns: []string{"location_type", "total_usd"},
			rows:    `[["home",7.75],["public",5.1],["supercharger",24]]`,
		},
		{
			name: "average trip distance by model",
			query: `SELECT v.model, avg(t.distance_km) AS avg_km
				FROM vehicles v JOIN trips t ON t.vehicle_id = v.id
				GROUP BY v.model ORDER BY v.model`,
			columns: []string{"model", "avg_km"},
			rows:    `[["model_3",45],["model_y",30]]`,
		},
		{
			name: "vehicle with most trips",
			query: `SELECT v.vin, count(*) AS trips
				FROM vehicles v JOIN trips t ON t.vehicle_id = v.id
				GROUP BY v.vin ORDER BY trips DESC LIMIT 1`,
			columns: []string{"vin", "trips"},
			rows:    `[["FLEET-01",3]]`,
		},
		{
			name: "aggregate independent one-to-many relationships",
			query: `WITH charge_totals AS (
					SELECT vehicle_id, sum(kwh_added) AS total_kwh FROM charging_sessions GROUP BY vehicle_id
				), trip_totals AS (
					SELECT vehicle_id, sum(distance_km) AS total_km FROM trips GROUP BY vehicle_id
				)
				SELECT v.vin, c.total_kwh, t.total_km FROM vehicles v
				LEFT JOIN charge_totals c ON c.vehicle_id = v.id
				LEFT JOIN trip_totals t ON t.vehicle_id = v.id ORDER BY v.id`,
			columns: []string{"vin", "total_kwh", "total_km"},
			rows:    `[["FLEET-01",65,90],["FLEET-02",15,90],["FLEET-03",45,60],["FLEET-04",null,null]]`,
		},
		{
			// Needs the vehicles.status comment: the code values alone do not say
			// which one means maintenance.
			name:    "vehicle in maintenance",
			query:   `SELECT vin FROM vehicles WHERE status = 2`,
			columns: []string{"vin"},
			rows:    `[["FLEET-03"]]`,
		},
		{
			// Needs the trips.energy_used comment: the column stores Wh, so summing
			// it without dividing by 1000 overstates kWh by 1000x.
			name: "trip energy in kWh per vehicle",
			query: `SELECT v.vin, sum(t.energy_used) / 1000.0 AS energy_kwh
				FROM vehicles v JOIN trips t ON t.vehicle_id = v.id
				GROUP BY v.vin ORDER BY v.vin`,
			columns: []string{"vin", "energy_kwh"},
			rows:    `[["FLEET-01",13.5],["FLEET-02",14.4],["FLEET-03",9]]`,
		},
		{
			name: "January includes the start and excludes the end",
			query: `SELECT count(*) AS trips FROM trips
				WHERE started_at >= TIMESTAMPTZ '2026-01-01 00:00:00+00'
				AND started_at < TIMESTAMPTZ '2026-02-01 00:00:00+00'`,
			columns: []string{"trips"},
			rows:    `[[5]]`,
		},
		{
			name: "read-only transaction and default execution policy",
			query: `SELECT current_setting('transaction_read_only') AS read_only,
				current_setting('statement_timeout')::interval = interval '30 seconds' AS timeout_set,
				current_setting('client_connection_check_interval')::interval = interval '1 second' AS client_check_set`,
			columns: []string{"read_only", "timeout_set", "client_check_set"},
			rows:    `[["on",true,true]]`,
		},
	})
}

// TestPostgresShop checks the repair-shop fixture, the second database of the
// multi-database demo: its catalog comments reach the client, and reference
// queries that depend on them return exact results.
// rowCount returns a table's exact row count.
func rowCount(t *testing.T, table schema.Table) int64 {
	t.Helper()
	if table.RowCount == nil || table.RowCountEstimated {
		t.Fatalf("%s: row count %s, want an exact count", table.Name, table.RowCountText())
	}
	return *table.RowCount
}

func TestPostgresShop(t *testing.T) {
	if os.Getenv("QUERYLYNX_SHOP_TEST_DSN") == "" {
		t.Skip("QUERYLYNX_SHOP_TEST_DSN is unset; see the README quickstart")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := dialExecutor(ctx, t, connector.ExecutionPolicy{})

	discovered, err := client.Introspect(ctx, shopConnID)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, table := range discovered.Tables {
		counts[table.Name] = rowCount(t, table)
	}
	if want := map[string]int64{"repair_tickets": 7}; !reflect.DeepEqual(counts, want) {
		t.Fatalf("discovered table counts %v, want %v", counts, want)
	}
	descriptions := map[string]string{}
	for _, column := range discovered.Tables[0].Columns {
		descriptions[column.Name] = column.Description
	}
	for column, want := range map[string]string{
		"closed_at":      "When the repair was finished; NULL while the ticket is open.",
		"estimate_cents": "Estimated repair cost, in US cents; divide by 100 for dollars.",
		"id":             "",
	} {
		if got := descriptions[column]; got != want {
			t.Errorf("description of repair_tickets.%s = %q, want %q", column, got, want)
		}
	}

	checkReferenceQueries(ctx, t, client, shopConnID, []referenceQuery{
		{
			// Needs both comments: an open ticket has no closed_at, and the
			// estimate is in cents. The walk-in customer is in scope here.
			name: "open repair cost per vehicle in dollars",
			query: `SELECT vin, count(*) AS tickets, sum(estimate_cents) / 100.0 AS estimate_usd
				FROM repair_tickets WHERE closed_at IS NULL GROUP BY vin ORDER BY vin`,
			columns: []string{"vin", "tickets", "estimate_usd"},
			rows:    `[["FLEET-01",1,420],["FLEET-03",2,1975],["WALKIN-17",1,380]]`,
		},
		{
			// The demo answer, once the fleet has named FLEET-03. Counting its
			// closed tires ticket would give 2615.
			name: "open repair cost for the vehicle in maintenance",
			query: `SELECT count(*) AS tickets, sum(estimate_cents) / 100.0 AS estimate_usd
				FROM repair_tickets WHERE vin = 'FLEET-03' AND closed_at IS NULL`,
			columns: []string{"tickets", "estimate_usd"},
			rows:    `[[2,1975]]`,
		},
		{
			// A complete empty result is the right answer: FLEET-04's only
			// ticket is closed. Dropping the open-ticket filter would return it.
			// No rows reach the host as JSON null, not [] (see NewMCPServer).
			name: "no open tickets for a vehicle whose tickets are all closed",
			query: `SELECT id, category, estimate_cents FROM repair_tickets
				WHERE vin = 'FLEET-04' AND closed_at IS NULL ORDER BY id`,
			columns: []string{"id", "category", "estimate_cents"},
			rows:    `null`,
		},
		{
			name:    "count of a nullable column skips open tickets",
			query:   `SELECT count(*) AS tickets, count(closed_at) AS closed FROM repair_tickets`,
			columns: []string{"tickets", "closed"},
			rows:    `[[7,3]]`,
		},
	})
}

// referenceQuery is SQL with its exact expected columns and rows (as JSON).
type referenceQuery struct {
	name    string
	query   string
	columns []string
	rows    string
}

// checkReferenceQueries runs each query on a connection, one subtest each, and
// compares columns and rows exactly.
func checkReferenceQueries(ctx context.Context, t *testing.T, client *executorclient.Client, connection string, queries []referenceQuery) {
	t.Helper()
	for _, tt := range queries {
		t.Run(tt.name, func(t *testing.T) {
			result, err := client.ValidateAndExecute(ctx, connection, tt.query)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(result.Columns, tt.columns) {
				t.Errorf("columns %v, want %v", result.Columns, tt.columns)
			}
			rows, err := json.Marshal(result.Rows)
			if err != nil {
				t.Fatal(err)
			}
			if string(rows) != tt.rows {
				t.Errorf("rows %s, want %s", rows, tt.rows)
			}
		})
	}
}
