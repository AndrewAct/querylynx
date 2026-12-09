package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"

	"querylynx/internal/agent"
	"querylynx/internal/config"
	"querylynx/internal/connector"
	"querylynx/internal/executor"
	"querylynx/internal/executorclient"
	llmregistry "querylynx/internal/llm/registry"
	"querylynx/internal/schema"
	"querylynx/internal/session"
)

// runAsk is the built-in pipeline for use without a host agent: it asks for an
// LLM provider and key, then answers questions about one configured
// connection. Queries go through an in-process MCP server, so they cross the
// same tool boundary and policy as a host agent's.
func runAsk(args []string) int {
	fs, configPath := newFlags("ask")
	connection := fs.String("connection", "", "configured connection to query (default: the only one, else a menu)")
	if fs.Parse(args) != nil {
		return 2
	}
	svc, cfg, err := openService(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "querylynx: %v\n", err)
		return 1
	}
	defer svc.Close()

	ctx := context.Background()
	client, err := executorclient.InProcess(ctx, executor.NewMCPServer(svc, openRecorder()))
	if err != nil {
		fmt.Fprintf(os.Stderr, "querylynx: %v\n", err)
		return 1
	}
	defer client.Close()

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 1<<20)
	fmt.Println("QueryLynx: ask in plain English (built-in pipeline)")

	name := *connection
	if name == "" {
		name = chooseConnection(cfg, in)
	}
	spec, ok := cfg.Connections[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "querylynx: unknown connection %q; configured: %v\n", name, cfg.Names())
		return 2
	}

	sess := startSession(ctx, client, name, spec.DialectName(), in)
	if sess == nil {
		return 1
	}
	askLoop(ctx, sess, in)
	return 0
}

func chooseConnection(cfg config.Config, in *bufio.Scanner) string {
	names := cfg.Names()
	if len(names) == 1 {
		return names[0]
	}
	fmt.Println("\nConnection:")
	for i, name := range names {
		fmt.Printf("  %d) %s", i+1, name)
		if d := cfg.Connections[name].Description; d != "" {
			fmt.Printf(": %s", d)
		}
		fmt.Println()
	}
	return names[choose(in, "  choose [1]: ", len(names), 1)-1]
}

// startSession asks for the LLM provider, key, and model, then discovers the
// schema. It returns nil when discovery fails, since a new key will not fix that.
func startSession(ctx context.Context, client *executorclient.Client, name, dialect string, in *bufio.Scanner) *session.Session {
	provider := chooseProvider(in)
	apiKey := readAPIKey(provider, in)
	model := promptDefault(in, fmt.Sprintf("model [%s]", orDefault(llmregistry.DefaultModel(provider), "provider default")), "")

	fmt.Printf("\nconnecting to %s and exploring the schema ...\n", name)
	sess, err := session.New(ctx, client, session.Params{
		Provider: provider, APIKey: apiKey, ModelID: model, Connection: name, Dialect: dialect,
	})
	if err != nil {
		fmt.Printf("✗ %v\n  run `querylynx doctor %s` to check the connection.\n", err, name)
		return nil
	}

	fmt.Printf("\n✓ connected (%s) — found %d tables\n", sess.Dialect, len(sess.Schema.Tables))
	for _, t := range sess.Schema.Tables {
		fmt.Printf("    %-24s %s rows\n", t.Name, rowCount(t))
	}
	return sess
}

func chooseProvider(in *bufio.Scanner) string {
	fmt.Println("\nLLM provider:")
	fmt.Println("  1) Anthropic")
	fmt.Println("  2) OpenAI")
	if choose(in, "  choose [1]: ", 2, 1) == 2 {
		return "openai"
	}
	return "anthropic"
}

func readAPIKey(provider string, in *bufio.Scanner) string {
	envVar := map[string]string{"anthropic": "ANTHROPIC_API_KEY", "openai": "OPENAI_API_KEY"}[provider]
	if envVar != "" {
		if v := os.Getenv(envVar); v != "" {
			fmt.Printf("  using API key from $%s\n", envVar)
			return v
		}
	}
	for {
		if key := readSecret(in, "  API key: "); key != "" {
			return key
		}
		fmt.Println("  an API key is required")
	}
}

// ----------------------------------------------------------------------------
// Ask loop
// ----------------------------------------------------------------------------

func askLoop(ctx context.Context, sess *session.Session, in *bufio.Scanner) {
	showTrace := false
	fmt.Println("\nAsk in plain English. Commands:  /trace   /tables   /exit")
	for {
		fmt.Print("\n> ")
		if !in.Scan() {
			return
		}
		q := strings.TrimSpace(in.Text())
		switch q {
		case "":
			continue
		case "/exit", "/quit":
			return
		case "/trace":
			showTrace = !showTrace
			fmt.Printf("trace: %s\n", onOff(showTrace))
			continue
		case "/tables":
			printSchema(sess.Schema)
			continue
		}

		ans, err := sess.Pipeline.Run(ctx, q)
		printAnswer(ans, err)
		if showTrace && ans != nil {
			printTrace(ans.Explainability)
		}
	}
}

// printAnswer shows the SQL and its rows, or the error and the last SQL tried.
func printAnswer(ans *agent.Answer, err error) {
	if err != nil {
		fmt.Printf("✗ %v\n", err)
		if ans != nil && ans.SQL != "" {
			fmt.Printf("  last SQL: %s\n", ans.SQL)
		}
		return
	}
	fmt.Printf("\nSQL: %s\n", ans.SQL)
	if ans.Attempts > 1 {
		fmt.Printf("(succeeded after %d attempts)\n", ans.Attempts)
	}
	printTable(ans.Result)
}

// ----------------------------------------------------------------------------
// Rendering
// ----------------------------------------------------------------------------

const maxDisplayRows = 50

func printTable(res connector.Result) {
	if len(res.Columns) == 0 {
		fmt.Println("(no columns returned)")
		return
	}
	rows, widths := formatCells(res)

	fmt.Println()
	printCells(res.Columns, widths)
	seps := make([]string, len(widths))
	for i, w := range widths {
		seps[i] = strings.Repeat("-", w)
	}
	printCells(seps, widths)

	shown := rows
	if len(shown) > maxDisplayRows {
		shown = shown[:maxDisplayRows]
	}
	for _, cs := range shown {
		printCells(cs, widths)
	}
	fmt.Printf("(%d rows", len(res.Rows))
	if len(rows) > maxDisplayRows {
		fmt.Printf(", showing first %d", maxDisplayRows)
	}
	if res.Truncated {
		fmt.Print("; truncated at the executor's row cap, so totals over these rows are incomplete")
	}
	fmt.Println(")")
}

// formatCells renders every value as clipped text and measures each column's
// width, header included.
func formatCells(res connector.Result) (rows [][]string, widths []int) {
	widths = make([]int, len(res.Columns))
	for i, c := range res.Columns {
		widths[i] = len(c)
	}
	rows = make([][]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		cs := make([]string, len(res.Columns))
		for i := range res.Columns {
			var v any
			if i < len(row) {
				v = row[i]
			}
			cs[i] = clip(cell(v), 40)
			if len(cs[i]) > widths[i] {
				widths[i] = len(cs[i])
			}
		}
		rows = append(rows, cs)
	}
	return rows, widths
}

func printCells(cells []string, widths []int) {
	parts := make([]string, len(cells))
	for i, c := range cells {
		parts[i] = fmt.Sprintf("%-*s", widths[i], c)
	}
	fmt.Println(strings.Join(parts, " | "))
}

func printTrace(ex agent.Explainability) {
	fmt.Printf("\ntrace %s\n", ex.TraceID)
	for _, s := range ex.Stages {
		status := s.Status
		if s.Error != "" {
			status = "error: " + s.Error
		}
		fmt.Printf("  %-11s %5dms  %s\n", s.Name, s.LatencyMS, status)
	}
}

func printSchema(s schema.Schema) {
	fmt.Printf("\nschema (%s):\n", s.DatabaseName)
	for _, t := range s.Tables {
		cols := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			cols[i] = c.Name
		}
		fmt.Printf("  %-24s (%s rows): %s\n", t.Name, rowCount(t), strings.Join(cols, ", "))
	}
}

// ----------------------------------------------------------------------------
// Small input helpers
// ----------------------------------------------------------------------------

func prompt(in *bufio.Scanner, label string) string {
	fmt.Print(label)
	if !in.Scan() {
		os.Exit(0)
	}
	return strings.TrimSpace(in.Text())
}

func promptDefault(in *bufio.Scanner, label, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", label, def)
	} else {
		fmt.Printf("%s: ", label)
	}
	if !in.Scan() {
		os.Exit(0)
	}
	v := strings.TrimSpace(in.Text())
	if v == "" {
		return def
	}
	return v
}

// choose reads a menu choice from 1 to count; anything else takes the default.
func choose(in *bufio.Scanner, label string, count, def int) int {
	fmt.Print(label)
	if !in.Scan() {
		os.Exit(0)
	}
	v := strings.TrimSpace(in.Text())
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > count {
		return def
	}
	return n
}

func readSecret(in *bufio.Scanner, label string) string {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		// Piped stdin: read through the shared scanner, which may already
		// have buffered this line.
		return prompt(in, label)
	}
	fmt.Print(label)
	b, err := term.ReadPassword(fd)
	fmt.Println()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func cell(v any) string {
	if v == nil {
		return "NULL"
	}
	return fmt.Sprintf("%v", v)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// rowCount renders a table's row count, marking a catalog estimate with "~".
func rowCount(t schema.Table) string {
	if t.RowCountEstimated {
		return fmt.Sprintf("~%d", t.RowCount)
	}
	return strconv.FormatInt(t.RowCount, 10)
}
