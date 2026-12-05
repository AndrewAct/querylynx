package postgres

import (
	"context"
	"slices"
	"testing"

	"querylynx/internal/connector"
)

// TestPostgresDiscoveryReadsBoundedRows lowers the per-scan row bound below the
// fixture's table sizes, so tables larger than the bound must report an
// estimated count instead of counting every row.
func TestPostgresDiscoveryReadsBoundedRows(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	c.scanRows = 4 // vehicles has 4 rows, charging_sessions 5, trips 6

	sc, err := c.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range sc.Tables {
		switch table.Name {
		case "vehicles":
			if table.RowCount != 4 || table.RowCountEstimated {
				t.Errorf("vehicles: count %d estimated %v, want an exact 4", table.RowCount, table.RowCountEstimated)
			}
			for _, col := range table.Columns {
				if col.Name == "model" {
					got := slices.Clone(col.SampleValues)
					slices.Sort(got)
					if want := []string{"model_3", "model_s", "model_y"}; !slices.Equal(got, want) {
						t.Errorf("vehicles.model samples %v, want %v", got, want)
					}
				}
			}
		case "charging_sessions", "trips":
			if !table.RowCountEstimated || table.RowCount <= int64(c.scanRows) {
				t.Errorf("%s: count %d estimated %v, want an estimate above %d", table.Name, table.RowCount, table.RowCountEstimated, c.scanRows)
			}
		}
	}
}
