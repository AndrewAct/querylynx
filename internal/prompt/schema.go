// Package prompt renders a dialect-neutral schema into compact text for LLM
// prompts. Shared by the table router (rag) and the text2sql agent so both see
// the schema described the same way.
package prompt

import (
	"fmt"
	"strings"

	"querylynx/internal/schema"
)

// Schema renders tables with row counts and descriptions, and columns with type,
// nullability, FK target, sample values, and description. Sample values show
// which values occur; catalog descriptions say what they mean (units, enum codes)
// when the names alone cannot.
func Schema(s schema.Schema) string {
	var b strings.Builder
	for _, t := range s.Tables {
		b.WriteString(heading(t))
		if d := oneLine(t.Description); d != "" {
			b.WriteString(" " + d)
		}
		b.WriteString("\n")
		fkByCol := make(map[string]schema.ForeignKey, len(t.ForeignKeys))
		for _, fk := range t.ForeignKeys {
			fkByCol[fk.Column] = fk
		}
		for _, c := range t.Columns {
			line := fmt.Sprintf("  - %s %s", c.Name, c.DataType)
			if c.Nullable {
				line += " NULL"
			}
			if fk, ok := fkByCol[c.Name]; ok {
				line += fmt.Sprintf(" -> %s.%s", fk.RefTable, fk.RefColumn)
			}
			if len(c.SampleValues) > 0 {
				line += " [e.g. " + strings.Join(c.SampleValues, ", ") + "]"
			}
			if d := oneLine(c.Description); d != "" {
				line += " -- " + d
			}
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// heading names a table with its row count, or a view, which has none.
func heading(t schema.Table) string {
	switch t.Kind {
	case schema.KindView:
		return fmt.Sprintf("View %s:", t.Name)
	case schema.KindMaterializedView:
		return fmt.Sprintf("Materialized view %s:", t.Name)
	default:
		return fmt.Sprintf("Table %s (%s rows):", t.Name, t.RowCountText())
	}
}

// oneLine collapses whitespace so a multi-line catalog comment cannot break the
// one-line-per-column layout.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Subset returns a copy of s containing only the named tables (schema order
// preserved). Unknown names are ignored.
func Subset(s schema.Schema, names []string) schema.Schema {
	keep := make(map[string]bool, len(names))
	for _, n := range names {
		keep[n] = true
	}
	out := schema.Schema{DatabaseName: s.DatabaseName}
	for _, t := range s.Tables {
		if keep[t.Name] {
			out.Tables = append(out.Tables, t)
		}
	}
	return out
}
