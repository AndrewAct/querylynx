package executor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"querylynx/internal/executor"
	"querylynx/internal/executorclient"
)

func TestPostgresFleet(t *testing.T) {
	dsn := os.Getenv("QUERYLYNX_TEST_DSN")
	if dsn == "" {
		t.Skip("QUERYLYNX_TEST_DSN is unset; see the README quickstart")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	server := executor.NewMCPServer(executor.NewService())
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, nil))
	t.Cleanup(httpServer.Close)

	client, err := executorclient.Dial(ctx, httpServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	const connID = "fleet"
	if err := client.OpenConnection(ctx, connID, "postgres", dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.CloseConnection(ctx, connID); err != nil {
			t.Errorf("close connection: %v", err)
		}
	})

	schema, err := client.Introspect(ctx, connID)
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int64, len(schema.Tables))
	for _, table := range schema.Tables {
		counts[table.Name] = table.RowCount
	}
	wantCounts := map[string]int64{"vehicles": 4, "charging_sessions": 5, "trips": 6}
	if !reflect.DeepEqual(counts, wantCounts) {
		t.Fatalf("discovered table counts %v, want %v", counts, wantCounts)
	}

	if _, err := client.ValidateAndExecute(ctx, connID, "SELECT missing_column FROM vehicles"); err == nil || !strings.Contains(err.Error(), "missing_column") {
		t.Fatalf("expected a missing-column error, got %v", err)
	}

	tests := []struct {
		name    string
		query   string
		columns []string
		rows    string
	}{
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
			name: "January includes the start and excludes the end",
			query: `SELECT count(*) AS trips FROM trips
				WHERE started_at >= TIMESTAMPTZ '2026-01-01 00:00:00+00'
				AND started_at < TIMESTAMPTZ '2026-02-01 00:00:00+00'`,
			columns: []string{"trips"},
			rows:    `[[5]]`,
		},
		{
			name: "read-only transaction and statement timeout",
			query: `SELECT current_setting('transaction_read_only') AS read_only,
				current_setting('statement_timeout')::interval = interval '10 seconds' AS timeout_set`,
			columns: []string{"read_only", "timeout_set"},
			rows:    `[["on",true]]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := client.ValidateAndExecute(ctx, connID, tt.query)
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
