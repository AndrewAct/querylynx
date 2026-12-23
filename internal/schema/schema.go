package schema

import "strconv"

// Column describes a single column (or field).
type Column struct {
	Name     string
	DataType string
	Nullable bool

	// Description is the column's documentation from the database catalog
	// (e.g. Postgres COMMENT ON COLUMN). Empty when the catalog has none. It is
	// read live on every introspection, so it changes with the DDL rather than
	// drifting in a separate hand-maintained file.
	Description string

	// SampleValues holds up to a handful of distinct values for low-cardinality
	// columns. It is populated by Connector.Introspect and feeds two things:
	//   1. RAG table routing — sample values make semantic matching far more accurate
	//      ("which table has charging cost?" matches a column whose samples look like money).
	//   2. Text2SQL generation — the model writes correct WHERE clauses when it can see
	//      that location_type is one of {home, supercharger, ...} rather than guessing.
	// Empty for high-cardinality columns (ids, free text, timestamps).
	SampleValues []string
}

// ForeignKey records a referential constraint discovered during introspection.
// It is dialect-neutral and exists to improve JOIN correctness in Text2SQL:
// the model is far less likely to hallucinate a join condition when the real
// FK relationships are spelled out in the prompt.
type ForeignKey struct {
	Column    string // local column on this table
	RefTable  string // referenced table
	RefColumn string // referenced column
}

// Kinds of Table.
const (
	KindTable            = "table"
	KindView             = "view"
	KindMaterializedView = "materialized view"
)

// Table describes a single table, view, or collection in a database.
type Table struct {
	// Name is how a query refers to the table: qualified ("ads.campaigns") when
	// the bare name would not find it.
	Name        string
	Kind        string
	Description string // catalog documentation (e.g. COMMENT ON TABLE); may be empty
	Columns     []Column
	// RowCount is a hint for routing and UX. It is nil for a view, whose rows
	// discovery does not count: reporting 0 would say the view is empty.
	RowCount *int64
	// RowCountEstimated is true when RowCount comes from catalog statistics
	// because the table is larger than discovery will scan.
	RowCountEstimated bool
	ForeignKeys       []ForeignKey
}

// RowCountText renders the row count for people and prompts: "~" marks an
// estimate and "?" a count that was not taken.
func (t Table) RowCountText() string {
	if t.RowCount == nil {
		return "?"
	}
	count := strconv.FormatInt(*t.RowCount, 10)
	if t.RowCountEstimated {
		return "~" + count
	}
	return count
}

// Schema is a dialect-neutral description of a database's structure,
// passed from Connector.Introspect to the prompt builder.
type Schema struct {
	DatabaseName string
	Tables       []Table
}
