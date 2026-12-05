package postgres

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"querylynx/internal/connector"
)

func TestList(t *testing.T) {
	if got := list([]string{"a"}, "table"); got != "1 table (a)" {
		t.Error(got)
	}
	if got := list([]string{"a", "b", "c", "d", "e", "f", "g"}, "table"); got != "7 tables (a, b, c, d, e, ...)" {
		t.Error(got)
	}
}

// TestPostgresDiagnoseReadOnlyRole: the fixture's reader role has SELECT only,
// so doctor must not warn about writes.
func TestPostgresDiagnoseReadOnlyRole(t *testing.T) {
	d := diagnose(t, testDSN(t))
	if d.CanWrite || len(d.Findings) != 0 {
		t.Fatalf("read-only role reported CanWrite=%v findings=%q", d.CanWrite, d.Findings)
	}
	if d.User != "querylynx_test_ro" || !strings.HasPrefix(d.Server, "PostgreSQL ") || d.Database == "" {
		t.Fatalf("diagnosis %+v", d)
	}
}

// TestPostgresDiagnoseWriterRole needs a role that can write, such as the
// database owner; CI passes its service superuser.
func TestPostgresDiagnoseWriterRole(t *testing.T) {
	dsn := os.Getenv("QUERYLYNX_TEST_WRITER_DSN")
	if dsn == "" {
		t.Skip("QUERYLYNX_TEST_WRITER_DSN is unset")
	}
	d := diagnose(t, dsn)
	if !d.CanWrite || len(d.Findings) == 0 {
		t.Fatalf("writer role reported CanWrite=%v findings=%q", d.CanWrite, d.Findings)
	}
}

func diagnose(t *testing.T, dsn string) connector.Diagnosis {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	c, err := New(ctx, connector.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	d, err := c.Diagnose(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", d)
	return d
}
