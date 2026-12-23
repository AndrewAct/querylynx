package executor_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"querylynx/internal/config"
	"querylynx/internal/connector"
	"querylynx/internal/executor"
	"querylynx/internal/executor/protocol"
	"querylynx/internal/executorclient"
)

// TestPostgresExecutionControls checks, over HTTP MCP, that each kind of failed
// query reaches the client as a classified error with the right retry advice.
// The statement timeout is shortened so the timeout case runs quickly.
func TestPostgresExecutionControls(t *testing.T) {
	dsn := os.Getenv("QUERYLYNX_TEST_DSN")
	if dsn == "" {
		t.Skip("QUERYLYNX_TEST_DSN is unset; see the README quickstart")
	}
	const timeout = 300 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := dialExecutor(ctx, t, connector.ExecutionPolicy{StatementTimeout: timeout})

	// Connect first: waking a sleeping hosted database takes seconds, and the
	// timeout case below measures only the query.
	if _, err := client.ValidateAndExecute(ctx, connID, `SELECT 1`); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		query     string
		code      string
		retryable bool
	}{
		{"statement timeout", `SELECT pg_sleep(5)`, "timeout", false},
		{"missing column", `SELECT missing_column FROM vehicles`, "query_error", true},
		{"write statement rejected before the database", `DELETE FROM trips`, "rejected", true},
		// The guard admits a WITH statement; the database must still refuse the
		// DELETE inside it. The read-only transaction is tested on its own in
		// the postgres package.
		{"write inside a CTE refused by the database",
			`WITH gone AS (DELETE FROM trips RETURNING id) SELECT count(*) FROM gone`, "rejected", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			_, err := client.ValidateAndExecute(ctx, connID, tt.query)
			var te *protocol.ToolError
			if !errors.As(err, &te) {
				t.Fatalf("want a *protocol.ToolError, got %T: %v", err, err)
			}
			if te.Code != tt.code || te.Retryable != tt.retryable {
				t.Fatalf("code=%s retryable=%v, want code=%s retryable=%v (%s)", te.Code, te.Retryable, tt.code, tt.retryable, te.Message)
			}
			if te.Hint == "" {
				t.Error("missing hint")
			}
			if tt.code == "timeout" {
				if te.TimeoutMS != timeout.Milliseconds() {
					t.Errorf("timeout_ms=%d, want %d", te.TimeoutMS, timeout.Milliseconds())
				}
				if te.ElapsedMS < timeout.Milliseconds() || time.Since(start) > 3*time.Second {
					t.Errorf("elapsed_ms=%d (wall %v): want the database to stop the query at about %v", te.ElapsedMS, time.Since(start), timeout)
				}
			}
		})
	}

	// The fixture must be unchanged after the write attempts.
	res, err := client.ValidateAndExecute(ctx, connID, `SELECT count(*) FROM trips`)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Rows[0][0]; got != float64(6) {
		t.Fatalf("trips count %v after write attempts, want 6", got)
	}
}

// These name the fixtures in the test configuration. Their connection strings
// come from the environment through dsn_env, as they would for a user.
const (
	connID      = "fleet"
	shopConnID  = "shop"
	storeConnID = "store"
)

// dialExecutor serves the fixture connections over Streamable HTTP, the
// transport of `querylynx serve`, and returns a client connected to it.
func dialExecutor(ctx context.Context, t *testing.T, policy connector.ExecutionPolicy) *executorclient.Client {
	t.Helper()
	cfg := config.Config{Connections: map[string]config.Connection{
		connID:      {DSNEnv: "QUERYLYNX_TEST_DSN", Description: "fleet fixture"},
		shopConnID:  {DSNEnv: "QUERYLYNX_SHOP_TEST_DSN", Description: "repair shop fixture"},
		storeConnID: {DSNEnv: "QUERYLYNX_STORE_TEST_DSN", Description: "online store and advertising fixture"},
	}}
	svc := executor.NewService(policy, cfg)
	t.Cleanup(func() { _ = svc.Close() })
	server := executor.NewMCPServer(svc, nil)
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, nil))
	t.Cleanup(httpServer.Close)
	client, err := executorclient.Dial(ctx, httpServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// TestPostgresRowCap checks that the row cap holds whatever LIMIT the query
// text contains, and that the result says when rows were cut off.
func TestPostgresRowCap(t *testing.T) {
	dsn := os.Getenv("QUERYLYNX_TEST_DSN")
	if dsn == "" {
		t.Skip("QUERYLYNX_TEST_DSN is unset; see the README quickstart")
	}
	const rowCap = 10
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := dialExecutor(ctx, t, connector.ExecutionPolicy{RowCap: rowCap})

	tests := []struct {
		name      string
		query     string
		rows      int
		truncated bool
		first     float64
	}{
		{"no LIMIT", `SELECT g FROM generate_series(1, 5000) g`, rowCap, true, 1},
		{"oversized LIMIT", `SELECT g FROM generate_series(1, 5000) g LIMIT 100000`, rowCap, true, 1},
		{"the word limit in a literal", `SELECT g, 'no limit here' AS note FROM generate_series(1, 5000) g`, rowCap, true, 1},
		{"LIMIT only in a subquery", `SELECT * FROM (SELECT g FROM generate_series(1, 5000) g LIMIT 4000) s`, rowCap, true, 1},
		{"LIMIT only in a CTE", `WITH s AS (SELECT g FROM generate_series(1, 5000) g LIMIT 4000) SELECT g FROM s`, rowCap, true, 1},
		{"ordering kept", `SELECT g FROM generate_series(1, 5000) g ORDER BY g DESC`, rowCap, true, 5000},
		{"exactly the cap", `SELECT g FROM generate_series(1, 10) g`, rowCap, false, 1},
		{"under the cap", `SELECT g FROM generate_series(1, 3) g`, 3, false, 1},
		{"trailing semicolon", `SELECT g FROM generate_series(1, 3) g;`, 3, false, 1},
		{"trailing line comment", "SELECT g FROM generate_series(1, 5000) g -- all of them", rowCap, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := client.ValidateAndExecute(ctx, connID, tt.query)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Rows) != tt.rows || res.Truncated != tt.truncated {
				t.Fatalf("rows=%d truncated=%v, want rows=%d truncated=%v", len(res.Rows), res.Truncated, tt.rows, tt.truncated)
			}
			if res.Rows[0][0] != tt.first {
				t.Errorf("first value %v, want %v", res.Rows[0][0], tt.first)
			}
		})
	}
}
