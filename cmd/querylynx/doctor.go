package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"querylynx/internal/executor"
	"querylynx/internal/schema"
)

// runDoctor checks each named (default: every) connection: that its secret is
// set, that it connects, whether its role could change data, and how much of
// its schema the catalog describes. It exits 1 when any connection fails;
// warnings alone exit 0.
func runDoctor(args []string) int {
	fs, configPath := newFlags("doctor")
	if fs.Parse(args) != nil {
		return 2
	}
	out := os.Stdout
	fmt.Fprintf(out, "querylynx %s\n", version)
	svc, cfg, err := openService(*configPath)
	if err != nil {
		fmt.Fprintf(out, "fail  %v\n", err)
		return 1
	}
	defer svc.Close()
	p := svc.Policy()
	fmt.Fprintf(out, "config  %s\npolicy  statement timeout %v, discovery timeout %v, row cap %d\n",
		cfg.Path, p.StatementTimeout, p.DiscoveryTimeout, p.RowCap)

	names := fs.Args()
	if len(names) == 0 {
		names = cfg.Names()
	}
	failed := false
	for _, name := range names {
		if !slices.Contains(cfg.Names(), name) {
			fmt.Fprintf(out, "\n%s\n  fail  not in the config; configured: %v\n", name, cfg.Names())
			failed = true
			continue
		}
		if passed, _ := checkConnection(context.Background(), out, svc, name); !passed {
			failed = true
		}
	}
	if failed {
		return 1
	}
	return 0
}

// checkConnection prints doctor's checks for one connection. passed is false
// when it cannot connect or discover the schema; canWrite reports a role that
// could change data.
func checkConnection(ctx context.Context, out io.Writer, svc *executor.Service, name string) (passed, canWrite bool) {
	for _, c := range svc.Connections() {
		if c.Name == name {
			fmt.Fprintf(out, "\n%s (%s)", c.Name, c.Dialect)
			if c.Description != "" {
				fmt.Fprintf(out, ": %s", c.Description)
			}
			fmt.Fprintln(out)
		}
	}
	start := time.Now()
	d, err := svc.Diagnose(ctx, name)
	if err != nil {
		fmt.Fprintf(out, "  fail  %v\n", err)
		return false, false
	}
	fmt.Fprintf(out, "  ok    connected in %v: %s, database %s, user %s\n",
		time.Since(start).Round(time.Millisecond), d.Server, d.Database, d.User)
	if d.CanWrite {
		fmt.Fprintln(out, "  warn  the role can change data; QueryLynx still runs every query read-only, but a role that cannot write is a second guarantee:")
	} else {
		fmt.Fprintln(out, "  ok    the role cannot change data")
	}
	for _, f := range d.Findings {
		fmt.Fprintf(out, "        - %s\n", f)
	}

	start = time.Now()
	sc, err := svc.Introspect(ctx, name)
	if err != nil {
		fmt.Fprintf(out, "  fail  schema discovery: %v\n", err)
		return false, d.CanWrite
	}
	tables, described, columns, describedCols := describedCounts(sc)
	fmt.Fprintf(out, "  ok    discovered %s and %s in %v; the catalog describes %d of the tables and %d of the columns\n",
		count(tables, "table"), count(columns, "column"), time.Since(start).Round(time.Millisecond), described, describedCols)
	if tables > 0 && described+describedCols == 0 {
		fmt.Fprintln(out, "  warn  no table or column comments: agents must guess codes and units from names (add COMMENT ON TABLE/COLUMN)")
	}
	return true, d.CanWrite
}

func describedCounts(sc schema.Schema) (tables, described, columns, describedCols int) {
	for _, t := range sc.Tables {
		tables++
		if t.Description != "" {
			described++
		}
		for _, c := range t.Columns {
			columns++
			if c.Description != "" {
				describedCols++
			}
		}
	}
	return
}

// count renders "1 table" or "3 tables".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
