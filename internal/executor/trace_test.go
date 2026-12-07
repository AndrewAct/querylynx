package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"querylynx/internal/config"
	"querylynx/internal/connector"
	"querylynx/internal/executor/protocol"
	"querylynx/internal/schema"
	"querylynx/internal/trace"
)

// fakeConnector answers without a database: a query naming bad_column fails as
// a retryable query error, any other query returns one row. Each call sleeps
// briefly so concurrent questions interleave.
type fakeConnector struct{}

const badColumnQuery = "SELECT bad_column FROM vehicles WHERE status = 2"

func (fakeConnector) Dialect() string   { return "fake" }
func (fakeConnector) QueryLang() string { return "SQL" }
func (fakeConnector) Close() error      { return nil }

func (fakeConnector) Introspect(context.Context) (schema.Schema, error) {
	time.Sleep(5 * time.Millisecond)
	return schema.Schema{Tables: []schema.Table{{Name: "vehicles"}}}, nil
}

func (fakeConnector) Validate(_ context.Context, query string) (string, error) { return query, nil }

func (fakeConnector) Execute(_ context.Context, query string) (connector.Result, error) {
	time.Sleep(5 * time.Millisecond)
	if strings.Contains(query, "bad_column") {
		return connector.Result{}, &connector.QueryError{Code: connector.CodeQuery, Err: errors.New(`column "bad_column" does not exist`)}
	}
	return connector.Result{Columns: []string{"vin"}, Rows: [][]any{{"FLEET-03"}}}, nil
}

// startFakeServer serves fake "fleet" and "shop" connections over MCP, recording into a
// temporary directory, and returns a function that opens a new client session
// (one per simulated host) and the trace directory.
func startFakeServer(t *testing.T) (connect func() *mcp.ClientSession, logDir string) {
	t.Helper()
	svc := NewService(connector.ExecutionPolicy{}, config.Config{Connections: map[string]config.Connection{
		"fleet": {DSN: "postgres://reader@127.0.0.1/fleet"},
		"shop":  {DSN: "postgres://reader@127.0.0.1/shop"},
	}})
	svc.open = func(context.Context, string, connector.Config) (connector.Connector, error) {
		return fakeConnector{}, nil
	}
	logDir = t.TempDir()
	rec, err := trace.Open(logDir, func(err error) { t.Errorf("recording failed: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	server := NewMCPServer(svc, rec)

	connect = func() *mcp.ClientSession {
		ctx := context.Background()
		serverEnd, clientEnd := mcp.NewInMemoryTransports()
		if _, err := server.Connect(ctx, serverEnd, nil); err != nil {
			t.Fatal(err)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test-host"}, nil).Connect(ctx, clientEnd, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	return connect, logDir
}

// callTool calls a tool and returns its trace_id and whether it failed.
func callTool(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) (traceID string, failed bool) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var body struct {
		TraceID string `json:"trace_id"`
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(raw, &body); err != nil || body.TraceID == "" {
		t.Fatalf("%s returned no trace_id: %s", tool, raw)
	}
	return body.TraceID, res.IsError
}

// readEvents returns every recorded event, in file order.
func readEvents(t *testing.T, logDir string) []trace.Event {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(logDir, "traces", "*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no trace files in %s (%v)", logDir, err)
	}
	var events []trace.Event
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(f)
		for lines.Scan() {
			var e trace.Event
			if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
				t.Fatalf("line is not one JSON event: %q: %v", lines.Text(), err)
			}
			events = append(events, e)
		}
		f.Close()
	}
	return events
}

// TestTraceKeepsConcurrentQuestionsApart is the trace ID acceptance test: the
// same question asked twice at once, one with a failed SQL attempt and a retry,
// yields two complete traces.
func TestTraceKeepsConcurrentQuestionsApart(t *testing.T) {
	connect, logDir := startFakeServer(t)
	const question = "Which vehicle is in maintenance?"
	const goodQuery = "SELECT vin FROM vehicles WHERE status = 2"

	ids := make([]string, 2)
	var wg sync.WaitGroup
	for host := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session := connect()
			id, _ := callTool(t, session, protocol.ToolIntrospect, map[string]any{"connection": "fleet", "question": question})
			if host == 0 {
				retryID, failed := callTool(t, session, protocol.ToolValidateAndExecute,
					map[string]any{"connection": "fleet", "query": badColumnQuery, "trace_id": id})
				if !failed || retryID != id {
					t.Errorf("failed attempt: failed=%v trace_id=%s, want true and %s", failed, retryID, id)
				}
			}
			finalID, failed := callTool(t, session, protocol.ToolValidateAndExecute,
				map[string]any{"connection": "fleet", "query": goodQuery, "trace_id": id})
			if failed || finalID != id {
				t.Errorf("final query: failed=%v trace_id=%s, want false and %s", failed, finalID, id)
			}
			ids[host] = id
		}()
	}
	wg.Wait()
	if ids[0] == ids[1] {
		t.Fatalf("both questions share trace %s", ids[0])
	}

	byTrace := map[string][]string{}
	for _, e := range readEvents(t, logDir) {
		if e.Orphaned {
			t.Errorf("event orphaned although the host sent a question: %+v", e)
		}
		step := e.Tool + ":" + e.Status
		if e.Question != "" {
			step += ":question"
		}
		byTrace[e.TraceID] = append(byTrace[e.TraceID], step)
	}
	want := map[string]string{
		ids[0]: "introspect:ok:question validate_and_execute:query_error validate_and_execute:ok",
		ids[1]: "introspect:ok:question validate_and_execute:ok",
	}
	if len(byTrace) != len(want) {
		t.Fatalf("got %d traces, want 2: %v", len(byTrace), byTrace)
	}
	for id, steps := range want {
		if got := strings.Join(byTrace[id], " "); got != steps {
			t.Errorf("trace %s:\n got  %s\n want %s", id, got, steps)
		}
	}
}

// TestTraceJoinsOneQuestionAcrossDatabases replays the 2026-12-06 rehearsal:
// one host session introspects fleet and shop at once, both calls carrying the
// question and neither a trace ID. Both databases must land in one trace.
func TestTraceJoinsOneQuestionAcrossDatabases(t *testing.T) {
	connect, logDir := startFakeServer(t)
	session := connect()
	const question = "What's the cost to finish maintenance for the vehicle in maintenance?"

	connections := []string{"fleet", "shop"}
	ids := make([]string, len(connections))
	var wg sync.WaitGroup
	for i, name := range connections {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[i], _ = callTool(t, session, protocol.ToolIntrospect, map[string]any{"connection": name, "question": question})
		}()
	}
	wg.Wait()
	if ids[0] != ids[1] {
		t.Fatalf("fleet trace %s and shop trace %s differ", ids[0], ids[1])
	}

	for _, e := range readEvents(t, logDir) {
		if e.TraceID != ids[0] {
			t.Errorf("%s event in trace %s, want %s", e.Connection, e.TraceID, ids[0])
		}
	}
}

// TestTraceRecordsCallsWithoutQuestion: a call carrying neither a question nor
// a trace ID is still recorded, marked orphaned, and gets an ID to pass back.
func TestTraceRecordsCallsWithoutQuestion(t *testing.T) {
	connect, logDir := startFakeServer(t)
	id, _ := callTool(t, connect(), protocol.ToolValidateAndExecute,
		map[string]any{"connection": "fleet", "query": "SELECT vin FROM vehicles"})

	events := readEvents(t, logDir)
	if len(events) != 1 || !events[0].Orphaned || events[0].TraceID != id {
		t.Fatalf("events %+v, want one orphaned event with trace %s", events, id)
	}
	if rows := events[0].Rows; rows == nil || *rows != 1 || len(events[0].Preview) != 1 {
		t.Fatalf("event should record 1 row and its preview: %+v", events[0])
	}

	readable, err := os.ReadFile(filepath.Join(logDir, "querylynx.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{id, "fleet", "validate_and_execute", "ok", "1 row", "(no question from the host)", "SELECT vin FROM vehicles"} {
		if !strings.Contains(string(readable), want) {
			t.Errorf("readable log lacks %q:\n%s", want, readable)
		}
	}
}
