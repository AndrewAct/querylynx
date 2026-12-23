package postgres

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"querylynx/internal/connector"
)

// These tests check that stopping the caller stops the database work, not just
// the caller's wait. Each one runs a uniquely named pg_sleep probe, confirms from
// a second connection that Postgres is running it, stops the caller, and then
// requires the probe to leave pg_stat_activity well before the statement timeout.

const probeSleep = "SELECT pg_sleep(20) AS %s"

// TestPostgresCancelStopsBackend covers a caller that cancels its context, as
// the MCP server does when the host cancels a tool call.
func TestPostgresCancelStopsBackend(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	probe := newProbe("cancel")
	callCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := c.Execute(callCtx, fmt.Sprintf(probeSleep, probe))
		done <- err
	}()

	observer := newObserver(t, dsn)
	observer.waitActive(probe)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("expected the canceled query to fail")
	}
	observer.requireGone(probe, 2*time.Second)
}

// TestPostgresKilledClientStopsBackend covers a client process that dies without
// sending anything, as when the host agent's terminal is closed. Only settings
// already in the database session can stop the query then.
func TestPostgresKilledClientStopsBackend(t *testing.T) {
	dsn := testDSN(t)
	probe := newProbe("killed")

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRunProbe$")
	cmd.Env = append(os.Environ(), "QUERYLYNX_HELPER_PROBE="+probe)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	observer := newObserver(t, dsn)
	observer.waitActive(probe)
	if err := cmd.Process.Kill(); err != nil { // SIGKILL: no cancel request is sent
		t.Fatal(err)
	}
	_ = cmd.Wait()
	observer.requireGone(probe, 3*time.Second)
}

// TestHelperRunProbe is the child process for TestPostgresKilledClientStopsBackend.
func TestHelperRunProbe(t *testing.T) {
	probe := os.Getenv("QUERYLYNX_HELPER_PROBE")
	if probe == "" {
		t.Skip("helper process only")
	}
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: os.Getenv("QUERYLYNX_TEST_DSN")})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Execute(ctx, fmt.Sprintf(probeSleep, probe))
}

func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("QUERYLYNX_TEST_DSN")
	if dsn == "" {
		t.Skip("QUERYLYNX_TEST_DSN is unset; see the README quickstart")
	}
	return dsn
}

func newProbe(kind string) string {
	return fmt.Sprintf("%s_probe_%d", kind, time.Now().UnixNano())
}

// observer watches pg_stat_activity from its own connection.
type observer struct {
	t    *testing.T
	conn *pgx.Conn
}

func newObserver(t *testing.T, dsn string) *observer {
	t.Helper()
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.DefaultQueryExecMode = pgx.QueryExecModeExec // as in New, for transaction poolers
	conn, err := pgx.ConnectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return &observer{t: t, conn: conn}
}

func (o *observer) active(probe string) bool {
	o.t.Helper()
	var n int
	err := o.conn.QueryRow(context.Background(), `select count(*) from pg_stat_activity
		where state = 'active' and pid <> pg_backend_pid() and query like '%' || $1 || '%'`, probe).Scan(&n)
	if err != nil {
		o.t.Fatal(err)
	}
	return n > 0
}

// waitActive fails the test unless the probe shows up, so a later "gone" result
// cannot pass because the observer never saw the query in the first place.
func (o *observer) waitActive(probe string) {
	o.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if o.active(probe) {
			return
		}
	}
	o.t.Fatalf("probe %s never became active", probe)
}

func (o *observer) requireGone(probe string, within time.Duration) {
	o.t.Helper()
	start := time.Now()
	for time.Since(start) < within {
		if !o.active(probe) {
			o.t.Logf("probe left pg_stat_activity %v after the caller stopped", time.Since(start).Round(10*time.Millisecond))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	o.t.Fatalf("probe %s still running in Postgres %v after the caller stopped", probe, within)
}

// TestPostgresReadOnlyTransactionRefusesWrites tests the read-only transaction
// on its own, below the guard and the row-cap wrapper that normally refuse a
// write first, so that layer is proven to hold if the others are bypassed.
func TestPostgresReadOnlyTransactionRefusesWrites(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	tx, err := c.beginReadOnly(ctx, c.policy.StatementTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `DELETE FROM trips`)
	qe, ok := connector.AsQueryError(c.classify(ctx, err, 0, 0))
	if !ok || qe.Code != connector.CodeReadOnly || qe.Retryable() {
		t.Fatalf("want a non-retryable read_only_violation, got %v", err)
	}
}
