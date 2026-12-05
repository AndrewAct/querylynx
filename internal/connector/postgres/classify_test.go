package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"querylynx/internal/connector"
)

func TestClassify(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	pgErr := func(code, msg string) error {
		return fmt.Errorf("postgres: execute: %w", &pgconn.PgError{Code: code, Message: msg})
	}
	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want connector.ErrorCode
	}{
		{"statement timeout", context.Background(), pgErr("57014", "canceling statement due to statement timeout"), connector.CodeTimeout},
		{"canceled by another session", context.Background(), pgErr("57014", "canceling statement due to user request"), connector.CodeCanceled},
		{"caller canceled first", canceled, pgErr("57014", "canceling statement due to user request"), connector.CodeCanceled},
		{"caller canceled, driver error", canceled, context.Canceled, connector.CodeCanceled},
		{"write in read-only transaction", context.Background(), pgErr("25006", "cannot execute DELETE in a read-only transaction"), connector.CodeReadOnly},
		{"data-modifying WITH in a subquery", context.Background(), pgErr("0A000", "WITH clause containing a data-modifying statement must be at the top level"), connector.CodeRejected},
		{"undefined column", context.Background(), pgErr("42703", `column "x" does not exist`), connector.CodeQuery},
		{"division by zero", context.Background(), pgErr("22012", "division by zero"), connector.CodeQuery},
		{"connection failure", context.Background(), pgErr("08006", "connection failure"), connector.CodeConnection},
		{"server shutting down", context.Background(), pgErr("57P01", "terminating connection due to administrator command"), connector.CodeConnection},
		{"network error", context.Background(), errors.New("dial tcp: connection refused"), connector.CodeConnection},
	}
	c := &Connector{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := c.classify(tt.ctx, tt.err, time.Second, 30*time.Second)
			qe, ok := connector.AsQueryError(got)
			if !ok {
				t.Fatalf("not a QueryError: %v", got)
			}
			if qe.Code != tt.want {
				t.Fatalf("code %s, want %s", qe.Code, tt.want)
			}
			if !errors.Is(got, tt.err) {
				t.Error("classified error does not wrap the original")
			}
			if (qe.Code == connector.CodeTimeout) != (qe.Timeout > 0) {
				t.Errorf("timeout %v recorded for code %s", qe.Timeout, qe.Code)
			}
		})
	}
}
