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
	const connID = "controls"
	if err := client.OpenConnection(ctx, connID, "postgres", dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.CloseConnection(context.Background(), connID) })

	tests := []struct {
		name      string
		query     string
		code      string
		retryable bool
	}{
		{"statement timeout", `SELECT pg_sleep(5)`, "timeout", false},
		{"missing column", `SELECT missing_column FROM vehicles`, "query_error", true},
		{"write statement rejected before the database", `DELETE FROM trips`, "rejected", true},
		// The guard admits a WITH statement; the read-only transaction must still
		// refuse the DELETE inside it.
		{"write inside a CTE refused by the database",
			`WITH gone AS (DELETE FROM trips RETURNING id) SELECT count(*) FROM gone`, "read_only_violation", false},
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

func dialExecutor(ctx context.Context, t *testing.T, policy connector.ExecutionPolicy) *executorclient.Client {
	t.Helper()
	server := executor.NewMCPServer(executor.NewService(policy))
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
