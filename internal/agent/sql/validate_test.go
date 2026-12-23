package sql

import (
	"testing"

	"querylynx/internal/schema"
)

func TestValidateTablesAcceptsQualifiedNames(t *testing.T) {
	s := schema.Schema{Tables: []schema.Table{{Name: "vehicles"}, {Name: "ads.campaigns"}}}
	for _, query := range []string{
		"select * from vehicles",
		"select * from public.vehicles",
		"select * from ads.campaigns",
	} {
		if err := ValidateTables(query, s); err != nil {
			t.Errorf("%s: %v", query, err)
		}
	}
	if err := ValidateTables("select * from ads.budgets", s); err == nil {
		t.Error("ads.budgets is not in the schema, want an error")
	}
}
