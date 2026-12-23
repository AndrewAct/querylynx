package postgres

import (
	"context"
	"encoding/json"
	"testing"

	"querylynx/internal/connector"
)

// TestPostgresValuesReachJSONUnchanged runs literals of the types real schemas
// use and compares the JSON a host receives. It needs no fixture table.
func TestPostgresValuesReachJSONUnchanged(t *testing.T) {
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: testDSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	const id = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	for _, tt := range []struct {
		name string
		expr string
		want string
	}{
		{"null", `null::uuid`, `null`},
		{"uuid", `'` + id + `'::uuid`, `"` + id + `"`},
		{"uuid array", `array['` + id + `', null]::uuid[]`, `["` + id + `",null]`},
		{"boolean", `true`, `true`},

		{"numeric drops padding zeros", `5.10::numeric(7,2)`, `5.1`},
		{"numeric zero", `0.00::numeric(7,2)`, `0`},
		{"integer keeps its zeros", `1200`, `1200`},
		{"negative fraction", `-0.05::numeric`, `-0.05`},
		{"15 digits stay a number", `1234567890123.45::numeric`, `1234567890123.45`},
		{"16 digits become text", `12345678901234.56::numeric`, `"12345678901234.56"`},
		{"bigint past 2^53", `9007199254740993::bigint`, `"9007199254740993"`},
		{"numeric NaN", `'NaN'::numeric`, `"NaN"`},

		{"float", `0.1::float8`, `0.1`},
		{"float exponent", `1e300::float8`, `1e+300`},
		{"float NaN", `'NaN'::float8`, `"NaN"`},
		{"float infinity", `'-Infinity'::float8`, `"-Infinity"`},

		{"date has no time", `date '2026-01-02'`, `"2026-01-02"`},
		{"timestamp keeps microseconds", `timestamp '2026-01-02 03:04:05.123456'`, `"2026-01-02 03:04:05.123456"`},
		{"time", `time '10:30'`, `"10:30:00"`},
		{"interval", `interval '1 day 2 hours'`, `"1 day 02:00:00"`},

		{"jsonb keeps big integers", `'{"id": 9007199254740993}'::jsonb`, `{"id":9007199254740993}`},
		{"text that looks like a number", `'007'::text`, `"007"`},
		{"text array", `array['a,b', 'c']`, `["a,b","c"]`},
		{"empty array", `'{}'::int[]`, `[]`},
		{"nested array stays text", `array[[1,2],[3,4]]`, `"{{1,2},{3,4}}"`},
		{"bytea", `'\x00ff'::bytea`, `"\\x00ff"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := c.Execute(ctx, "select "+tt.expr+" as v")
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(res.Rows[0][0])
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("%s = %s, want %s", tt.expr, got, tt.want)
			}
		})
	}
}

// TestPostgresDatesIgnoreTheRoleDateStyle: a role or database may default to
// day-first dates, which a reader could take for month-first.
func TestPostgresDatesIgnoreTheRoleDateStyle(t *testing.T) {
	readerDSN, writer := scratchDatabase(t)
	setDatabaseDefault(t, writer, "datestyle = 'SQL, DMY'")
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: readerDSN})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	res, err := c.Execute(ctx, `select date '2026-02-01' as v, current_setting('datestyle') as style`)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Rows[0][0]; got != "2026-02-01" {
		t.Errorf("date %v, want 2026-02-01", got)
	}
	// DMY proves the database default arrived, so the check above means something.
	if got := res.Rows[0][1]; got != "ISO, DMY" {
		t.Errorf("datestyle %v, want ISO, DMY", got)
	}
}
