package prompt_test

import (
	"strings"
	"testing"

	"querylynx/internal/prompt"
	"querylynx/internal/schema"
)

func rows(n int64) *int64 { return &n }

func TestSchemaRendersDescriptions(t *testing.T) {
	s := schema.Schema{Tables: []schema.Table{
		{
			Name:        "vehicles",
			Description: "Registered vehicles.",
			RowCount:    rows(4),
			Columns: []schema.Column{
				{Name: "id", DataType: "bigint"},
				{
					Name:         "status",
					DataType:     "smallint",
					Description:  "Status code:\n  1 = in service,\n  2 = in maintenance.",
					SampleValues: []string{"1", "2"},
				},
			},
		},
		{
			Name:     "trips",
			RowCount: rows(6),
			Columns: []schema.Column{
				{Name: "vehicle_id", DataType: "bigint", Description: "   "},
			},
			ForeignKeys: []schema.ForeignKey{{Column: "vehicle_id", RefTable: "vehicles", RefColumn: "id"}},
		},
	}}

	want := "Table vehicles (4 rows): Registered vehicles.\n" +
		"  - id bigint\n" +
		"  - status smallint [e.g. 1, 2] -- Status code: 1 = in service, 2 = in maintenance.\n" +
		"Table trips (6 rows):\n" +
		"  - vehicle_id bigint -> vehicles.id\n"
	if got := prompt.Schema(s); got != want {
		t.Errorf("Schema() =\n%s\nwant\n%s", got, want)
	}
}

func TestSchemaMarksEstimatedRowCounts(t *testing.T) {
	got := prompt.Schema(schema.Schema{Tables: []schema.Table{
		{Name: "events", RowCount: rows(2500000), RowCountEstimated: true},
		{Name: "users", RowCount: rows(12)},
	}})
	for _, want := range []string{"Table events (~2500000 rows):", "Table users (12 rows):"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
