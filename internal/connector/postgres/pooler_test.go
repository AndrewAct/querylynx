package postgres

import (
	"context"
	"fmt"
	"testing"

	"querylynx/internal/connector"
)

// TestPostgresLeavesNoPreparedStatements: behind a transaction pooler, a named
// statement left on a server connection breaks the next client that gets it.
func TestPostgresLeavesNoPreparedStatements(t *testing.T) {
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: testDSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	// Count only what this test adds: a pooled connection may already carry
	// statements that other clients left.
	res, err := c.Execute(ctx, `select clock_timestamp()::text`)
	if err != nil {
		t.Fatal(err)
	}
	start := res.Rows[0][0]
	if _, err := c.Introspect(ctx); err != nil {
		t.Fatal(err)
	}
	res, err = c.Execute(ctx, fmt.Sprintf(
		`select count(*) = 0 from pg_prepared_statements where prepare_time >= '%s'`, start))
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows[0][0] != true {
		t.Error("discovery left prepared statements on the server connection")
	}
}
