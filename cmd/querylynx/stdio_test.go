package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"querylynx/internal/trace"
)

// TestMain lets a test start this test binary as `querylynx ...`: with
// QUERYLYNX_TEST_RUN_MAIN set, it runs main with the process arguments.
func TestMain(m *testing.M) {
	if os.Getenv("QUERYLYNX_TEST_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// TestMCPStdoutCarriesOnlyProtocol drives `querylynx mcp` over real pipes,
// including failing calls, and requires every stdout line to be a JSON-RPC
// message: one stray log line on stdout breaks the host's protocol stream.
// Logs must still be written, to stderr.
func TestMCPStdoutCarriesOnlyProtocol(t *testing.T) {
	s := startMCP(t, `{"connections": {"fleet": {"dsn_env": "QUERYLYNX_UNSET_TEST_DSN", "description": "fleet fixture"}}}`)

	tools := s.call(t, "tools/list", map[string]any{})
	var listed struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	mustDecode(t, tools.Result, &listed)
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
		if !strings.Contains(tool.Description, `"fleet" (postgres: fleet fixture)`) {
			t.Errorf("%s description does not list the configured connection: %s", tool.Name, tool.Description)
		}
		if strings.Contains(strings.ToLower(string(tool.InputSchema)), "dsn") {
			t.Errorf("%s accepts a connection string: %s", tool.Name, tool.InputSchema)
		}
	}
	slices.Sort(names)
	if want := []string{"introspect", "validate_and_execute"}; !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}

	// Failures must come back as tool errors on the protocol stream.
	for _, tt := range []struct {
		tool       string
		args       map[string]any
		wantInText string
	}{
		{"introspect", map[string]any{"connection": "fleet"}, "QUERYLYNX_UNSET_TEST_DSN is unset"},
		{"validate_and_execute", map[string]any{"connection": "nope", "query": "SELECT 1"}, `unknown connection "nope"`},
	} {
		res := s.toolCall(t, tt.tool, tt.args)
		if !res.IsError || !strings.Contains(res.text(), tt.wantInText) {
			t.Errorf("%s: isError=%v text=%q, want an error containing %q", tt.tool, res.IsError, res.text(), tt.wantInText)
		}
	}
	unknown := s.call(t, "no/such/method", map[string]any{})
	if unknown.Error == nil {
		t.Error("unknown method: want a JSON-RPC error")
	}

	stderr := s.stop(t)
	if !strings.Contains(stderr, "serving MCP over stdio") {
		t.Errorf("stderr lacks the startup log: %q", stderr)
	}
}

// TestMCPConnectionErrorsHideThePassword opens connections whose strings carry
// fake passwords and fail in different places: pgx's parse error redacts only
// a URI's user-info password, so one in the query string or a key=value DSN
// could reach the model through the tool result. The whole stdout transcript
// and stderr must be free of every password, decoded or percent-encoded.
func TestMCPConnectionErrorsHideThePassword(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		secrets []string
	}{
		{
			name:    "query_password",
			dsn:     "postgres://reader@127.0.0.1:1/fleet?password=QueryParam%21Secret&sslmode=bogus",
			secrets: []string{"QueryParam!Secret", "QueryParam%21Secret"},
		},
		{
			name:    "keyvalue_password",
			dsn:     "host=127.0.0.1 port=1 user=reader password='KeyValue Secret' sslmode=bogus",
			secrets: []string{"KeyValue Secret"},
		},
		{
			name:    "userinfo_password",
			dsn:     "postgres://reader:UserInfo%2FSecret@127.0.0.1:1/fleet?connect_timeout=1",
			secrets: []string{"UserInfo/Secret", "UserInfo%2FSecret"},
		},
	}

	connections := map[string]any{}
	for _, c := range cases {
		envName := "QUERYLYNX_FAKE_DSN_" + strings.ToUpper(c.name)
		t.Setenv(envName, c.dsn)
		connections[c.name] = map[string]any{"dsn_env": envName}
	}
	configJSON, err := json.Marshal(map[string]any{"connections": connections})
	if err != nil {
		t.Fatal(err)
	}
	s := startMCP(t, string(configJSON))

	for _, c := range cases {
		res := s.toolCall(t, "introspect", map[string]any{"connection": c.name})
		if !res.IsError || !strings.Contains(res.text(), "connection") {
			t.Errorf("%s: isError=%v text=%q, want a connection error", c.name, res.IsError, res.text())
		}
	}
	stderr := s.stop(t)
	logs := readLogDir(t, s.logDir)
	if !strings.Contains(logs, "connection_error") {
		t.Errorf("the failed calls were not recorded:\n%s", logs)
	}

	for _, c := range cases {
		for _, secret := range c.secrets {
			if strings.Contains(s.stdout.String(), secret) {
				t.Errorf("%s: MCP stdout contains the password %q:\n%s", c.name, secret, s.stdout)
			}
			if strings.Contains(stderr, secret) {
				t.Errorf("%s: stderr contains the password %q:\n%s", c.name, secret, stderr)
			}
			if strings.Contains(logs, secret) {
				t.Errorf("%s: the trace log contains the password %q", c.name, secret)
			}
		}
	}
}

// readLogDir returns every file under a session's log directory, concatenated.
func readLogDir(t *testing.T, dir string) string {
	t.Helper()
	var all strings.Builder
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		all.Write(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all.String()
}

// TestPostgresMCPStdio runs the fixture through the real stdio transport: schema
// discovery, a reference query, and a timeout reported as a classified error.
func TestPostgresMCPStdio(t *testing.T) {
	if os.Getenv("QUERYLYNX_TEST_DSN") == "" {
		t.Skip("QUERYLYNX_TEST_DSN is unset; see the README quickstart")
	}
	t.Setenv("QUERYLYNX_STATEMENT_TIMEOUT", "300ms")
	s := startMCP(t, `{"connections": {"fleet": {"dsn_env": "QUERYLYNX_TEST_DSN"}}}`)

	introspect := s.toolCall(t, "introspect", map[string]any{"connection": "fleet"})
	if introspect.IsError || !strings.Contains(introspect.text(), "watt-hours") {
		t.Fatalf("introspect: isError=%v, want the trips.energy_used comment in %.300s", introspect.IsError, introspect.text())
	}

	query := s.toolCall(t, "validate_and_execute", map[string]any{
		"connection": "fleet",
		"query":      "SELECT model, count(*) AS vehicles FROM vehicles GROUP BY model ORDER BY model",
	})
	var out struct {
		Result struct {
			Rows      [][]any
			Truncated bool
		} `json:"result"`
	}
	mustDecode(t, query.StructuredContent, &out)
	if got, _ := json.Marshal(out.Result.Rows); string(got) != `[["model_3",2],["model_s",1],["model_y",1]]` || out.Result.Truncated {
		t.Fatalf("rows %s truncated %v", got, out.Result.Truncated)
	}

	slow := s.toolCall(t, "validate_and_execute", map[string]any{"connection": "fleet", "query": "SELECT pg_sleep(5)"})
	var failure struct {
		Error struct {
			Code      string `json:"code"`
			Retryable bool   `json:"retryable"`
		} `json:"error"`
	}
	mustDecode(t, slow.StructuredContent, &failure)
	if !slow.IsError || failure.Error.Code != "timeout" || failure.Error.Retryable {
		t.Fatalf("slow query: isError=%v error=%+v", slow.IsError, failure.Error)
	}
	s.stop(t)
}

// TestPostgresMCPStdioTwoDatabases answers one question from two databases the
// way a host agent does: the fleet says which vehicle is in maintenance, and the
// shop, a separate database with its own reader, holds that vehicle's open
// repair tickets. Each call must reach its own database, and the trace must
// record all of them under one trace ID with the connection each one used.
func TestPostgresMCPStdioTwoDatabases(t *testing.T) {
	for _, env := range []string{"QUERYLYNX_TEST_DSN", "QUERYLYNX_SHOP_TEST_DSN"} {
		if os.Getenv(env) == "" {
			t.Skip(env + " is unset; see the README quickstart")
		}
	}
	s := startMCP(t, `{"connections": {
		"fleet": {"dsn_env": "QUERYLYNX_TEST_DSN", "description": "fleet fixture"},
		"shop": {"dsn_env": "QUERYLYNX_SHOP_TEST_DSN", "description": "repair shop fixture"}
	}}`)

	// The host learns both connections from the tool descriptions.
	var listed struct {
		Tools []struct{ Description string } `json:"tools"`
	}
	mustDecode(t, s.call(t, "tools/list", map[string]any{}).Result, &listed)
	for _, tool := range listed.Tools {
		for _, connection := range []string{`"fleet" (postgres: fleet fixture)`, `"shop" (postgres: repair shop fixture)`} {
			if !strings.Contains(tool.Description, connection) {
				t.Errorf("tool description does not list %s: %s", connection, tool.Description)
			}
		}
	}

	const question = "What will the open repairs on the vehicle in maintenance cost?"
	introspect := s.toolCall(t, "introspect", map[string]any{"connection": "shop", "question": question})
	var discovered struct {
		TraceID string `json:"trace_id"`
		Schema  struct {
			DatabaseName string
			Tables       []struct{ Name string }
		} `json:"schema"`
	}
	mustDecode(t, introspect.StructuredContent, &discovered)
	if introspect.IsError || discovered.Schema.DatabaseName != "querylynx_shop" ||
		len(discovered.Schema.Tables) != 1 || discovered.Schema.Tables[0].Name != "repair_tickets" {
		t.Fatalf("shop introspect: isError=%v schema=%+v, want only repair_tickets in querylynx_shop", introspect.IsError, discovered.Schema)
	}
	// Both traps are defined only by catalog comments.
	for _, comment := range []string{"NULL while the ticket is open", "in US cents"} {
		if !strings.Contains(introspect.text(), comment) {
			t.Errorf("shop introspect lacks the comment %q", comment)
		}
	}
	traceID := discovered.TraceID

	// query runs SQL for the question and returns the rows as JSON.
	query := func(connection, sql string) string {
		t.Helper()
		res := s.toolCall(t, "validate_and_execute", map[string]any{"connection": connection, "query": sql, "trace_id": traceID})
		if res.IsError {
			t.Fatalf("%s: %s", connection, res.text())
		}
		var out struct {
			Result struct{ Rows [][]any } `json:"result"`
		}
		mustDecode(t, res.StructuredContent, &out)
		rows, err := json.Marshal(out.Result.Rows)
		if err != nil {
			t.Fatal(err)
		}
		return string(rows)
	}

	if got := query("fleet", "SELECT vin FROM vehicles WHERE status = 2"); got != `[["FLEET-03"]]` {
		t.Fatalf("vehicle in maintenance: %s", got)
	}
	// The VIN found in the fleet filters the shop. Closed tickets, other fleet
	// vehicles, and walk-in customers are out of scope.
	openTickets := `SELECT category, estimate_cents / 100.0 AS estimate_usd FROM repair_tickets
		WHERE vin = 'FLEET-03' AND closed_at IS NULL ORDER BY id`
	if got := query("shop", openTickets); got != `[["battery",1850],["software",125]]` {
		t.Errorf("open tickets for FLEET-03: %s", got)
	}

	// The shop connection is a different database: the fleet's table is not there.
	wrongDatabase := s.toolCall(t, "validate_and_execute", map[string]any{
		"connection": "shop", "query": "SELECT vin FROM vehicles", "trace_id": traceID,
	})
	if !wrongDatabase.IsError || !strings.Contains(wrongDatabase.text(), "vehicles") {
		t.Errorf("fleet table through the shop connection: isError=%v text=%q, want an error", wrongDatabase.IsError, wrongDatabase.text())
	}
	s.stop(t)

	var connections []string
	for _, event := range readTraceEvents(t, s.logDir) {
		if event.TraceID != traceID {
			t.Errorf("event %s on %s has trace ID %q, want %q", event.Tool, event.Connection, event.TraceID, traceID)
		}
		connections = append(connections, event.Connection)
	}
	if want := []string{"shop", "fleet", "shop", "shop"}; !slices.Equal(connections, want) {
		t.Errorf("traced connections %v, want %v", connections, want)
	}
}

// readTraceEvents decodes every event in a session's daily JSONL trace files.
func readTraceEvents(t *testing.T, logDir string) []trace.Event {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(logDir, "traces", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var events []trace.Event
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var event trace.Event
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("trace line %q: %v", line, err)
			}
			events = append(events, event)
		}
	}
	return events
}

// stdioSession is a `querylynx mcp` child process. Every stdout line it reads
// must parse as a JSON-RPC 2.0 message.
type stdioSession struct {
	logDir string // where this session's trace log is written
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  *bufio.Scanner
	stdout *strings.Builder // every protocol line read so far
	stderr *strings.Builder
	nextID int
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type toolResult struct {
	IsError           bool            `json:"isError"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	Content           []struct {
		Text string `json:"text"`
	} `json:"content"`
}

func (r toolResult) text() string {
	var b strings.Builder
	for _, c := range r.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

func startMCP(t *testing.T, configJSON string) *stdioSession {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(configJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	// Each session records into its own directory, never the user's real log.
	logDir := t.TempDir()
	cmd := exec.Command(os.Args[0], "mcp", "--config", path)
	cmd.Env = append(os.Environ(), "QUERYLYNX_TEST_RUN_MAIN=1", trace.EnvDir+"="+logDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	s := &stdioSession{
		logDir: logDir,
		cmd:    cmd,
		stdin:  stdin,
		lines:  bufio.NewScanner(stdout),
		stdout: &strings.Builder{},
		stderr: &strings.Builder{},
	}
	s.lines.Buffer(make([]byte, 0, 64*1024), 16<<20)
	cmd.Stderr = s.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	s.call(t, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "stdio-test", "version": "0"},
	})
	s.send(t, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return s
}

func (s *stdioSession) send(t *testing.T, msg map[string]any) {
	t.Helper()
	b, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.stdin.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

// call sends one request and reads stdout until its response arrives.
func (s *stdioSession) call(t *testing.T, method string, params any) rpcResponse {
	t.Helper()
	s.nextID++
	id := s.nextID
	s.send(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	for {
		resp, ok := s.readLine(t)
		if !ok {
			t.Fatalf("%s: stdout closed before the response; stderr: %s", method, s.stderr)
		}
		if resp.ID != nil && *resp.ID == id {
			return resp
		}
	}
}

func (s *stdioSession) toolCall(t *testing.T, name string, args map[string]any) toolResult {
	t.Helper()
	resp := s.call(t, "tools/call", map[string]any{"name": name, "arguments": args})
	if resp.Error != nil {
		t.Fatalf("%s: JSON-RPC error %s", name, resp.Error.Message)
	}
	var res toolResult
	mustDecode(t, resp.Result, &res)
	return res
}

// readLine reads one stdout line and fails the test unless it is JSON-RPC 2.0.
func (s *stdioSession) readLine(t *testing.T) (rpcResponse, bool) {
	t.Helper()
	if !s.lines.Scan() {
		return rpcResponse{}, false
	}
	var resp rpcResponse
	if err := json.Unmarshal(s.lines.Bytes(), &resp); err != nil || resp.JSONRPC != "2.0" {
		t.Fatalf("stdout carried a non-protocol line: %q", s.lines.Text())
	}
	s.stdout.Write(s.lines.Bytes())
	s.stdout.WriteByte('\n')
	return resp, true
}

// stop closes stdin, as a host does at the end of a session, checks the rest of
// stdout, and requires a clean exit. It returns stderr.
func (s *stdioSession) stop(t *testing.T) string {
	t.Helper()
	_ = s.stdin.Close()
	for {
		if _, ok := s.readLine(t); !ok {
			break
		}
	}
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("querylynx mcp exited with %v after stdin closed; stderr: %s", err, s.stderr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("querylynx mcp did not exit after stdin closed")
	}
	return s.stderr.String()
}

func mustDecode(t *testing.T, raw json.RawMessage, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(fmt.Errorf("decode %.200s: %w", raw, err))
	}
}
