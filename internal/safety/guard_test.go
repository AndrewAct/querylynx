package safety_test

import (
	"strings"
	"testing"

	"querylynx/internal/safety"
)

func TestGuardCheck(t *testing.T) {
	tests := []struct {
		name  string
		query string
		error string
	}{
		{name: "select", query: "  select id from vehicles;  "},
		{name: "common table expression", query: "WITH fleet AS (SELECT id FROM vehicles) SELECT id FROM fleet"},
		{name: "empty", query: " ; ", error: "empty query"},
		{name: "write", query: "UPDATE vehicles SET model = 'model_y'", error: "only SELECT/WITH"},
		{name: "multiple statements", query: "SELECT 1; SELECT 2", error: "stacked statements"},
	}

	guard := safety.New()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := guard.Check(tt.query)
			if tt.error == "" {
				if err != nil {
					t.Fatalf("expected query to pass: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.error) {
				t.Fatalf("got %v, want error containing %q", err, tt.error)
			}
		})
	}
}
