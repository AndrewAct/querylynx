package postgres

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// maxExactDigits is how many significant decimal digits a JSON number keeps in
// every client: most parse numbers as 64-bit floats, which preserve any
// 15-digit decimal but not every longer one.
const maxExactDigits = 15

// textResults asks Postgres to send every column in its own text form. That
// text is right for every type, including enums and extension types pgx does
// not know, so jsonValue only has to name the types JSON can represent.
var textResults = pgx.QueryResultFormats{pgx.TextFormatCode}

// jsonRow converts the current row of a textResults query.
func jsonRow(rows pgx.Rows) ([]any, error) {
	types := rows.Conn().TypeMap()
	fields := rows.FieldDescriptions()
	out := make([]any, len(fields))
	for i, raw := range rows.RawValues() {
		if raw == nil { // SQL NULL
			continue
		}
		value, err := jsonValue(types, fields[i].DataTypeOID, string(raw))
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", fields[i].Name, err)
		}
		out[i] = value
	}
	return out, nil
}

// jsonValue converts one non-null value from Postgres text to a value that
// marshals to JSON without changing it. Types without an exact JSON form (uuid,
// dates, intervals, enums, ...) stay the text Postgres printed.
func jsonValue(types *pgtype.Map, oid uint32, text string) (any, error) {
	switch oid {
	case pgtype.BoolOID:
		return text == "t", nil
	case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID, pgtype.NumericOID:
		return exactNumber(text), nil
	case pgtype.Float4OID, pgtype.Float8OID:
		return floatNumber(text), nil
	case pgtype.JSONOID, pgtype.JSONBOID:
		return json.RawMessage(text), nil
	}
	if t, ok := types.TypeForOID(oid); ok {
		if array, ok := t.Codec.(*pgtype.ArrayCodec); ok {
			return jsonArray(types, oid, array.ElementType.OID, text)
		}
	}
	return text, nil
}

// jsonArray converts a one-dimensional array element by element. An array with
// more dimensions stays text, because flattening it would lose its shape.
func jsonArray(types *pgtype.Map, arrayOID, elementOID uint32, text string) (any, error) {
	var array pgtype.Array[*string]
	if err := types.Scan(arrayOID, pgx.TextFormatCode, []byte(text), &array); err != nil {
		return nil, fmt.Errorf("parse array: %w", err)
	}
	if len(array.Dims) > 1 {
		return text, nil
	}
	out := make([]any, len(array.Elements))
	for i, element := range array.Elements {
		if element == nil { // SQL NULL
			continue
		}
		value, err := jsonValue(types, elementOID, *element)
		if err != nil {
			return nil, err
		}
		out[i] = value
	}
	return out, nil
}

// exactNumber returns an integer or numeric as a JSON number without padding
// zeros (5.10 becomes 5.1), or as text when a client could round it: more than
// maxExactDigits significant digits, NaN, or Infinity.
func exactNumber(text string) any {
	number := text
	if strings.Contains(number, ".") {
		number = strings.TrimRight(number, "0")
		number = strings.TrimSuffix(number, ".")
	}
	digits := strings.Replace(strings.TrimPrefix(number, "-"), ".", "", 1)
	if len(strings.TrimLeft(digits, "0")) > maxExactDigits || !json.Valid([]byte(number)) {
		return text
	}
	return json.Number(number)
}

// floatNumber returns a float as a JSON number, or as text for NaN and
// Infinity, which JSON cannot represent.
func floatNumber(text string) any {
	if !json.Valid([]byte(text)) {
		return text
	}
	return json.Number(text)
}
