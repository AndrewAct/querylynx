package executor

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"querylynx/internal/connector"
	"querylynx/internal/executor/protocol"
	"querylynx/internal/trace"
)

// NewMCPServer exposes a Service as an MCP server with two tools. Hosts and the
// built-in CLI drive the executor only through these tools, so the security
// boundary (read-only role + read-only transaction + execution policy) stays in
// one place whichever model writes the SQL. Tools take a connection name; the
// connection string stays in local configuration and the environment. Every
// call is recorded through rec (nil records nothing).
//
// Tool handlers return their output as `any` (not a typed Out): the SDK builds,
// advertises, and enforces an output JSON schema only when Out is a concrete type,
// so the tools publish no output schema and their structured JSON goes out
// unvalidated. Empty nested slices are not the obstacle: they marshal to JSON
// null, and the pinned jsonschema-go infers a Go slice as null or array. Before
// switching to a typed Out, check the real payloads (empty schema, table without
// keys, query without rows) against the generated schema. Inputs stay typed, so
// the tools still advertise precise input schemas.
func NewMCPServer(svc *Service, rec *trace.Recorder) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: protocol.ServerName, Version: protocol.ServerVersion}, nil)
	conns := describeConnections(svc.Connections())
	traces := &sessionTraces{}

	mcp.AddTool(s, &mcp.Tool{
		Name: protocol.ToolIntrospect,
		Description: "Describe a database: tables and views in every schema the role can read, columns, types, table and column " +
			"descriptions from the database catalog, foreign keys, row counts, and sample values for columns whose values repeat, such as a status. " +
			"Views have neither row counts (null means not counted) nor sample values. " +
			"Use each table's Name as given: it includes the schema when a query needs it. Read the descriptions before writing SQL: " +
			"they define codes and units the names do not. " + traceUsage + " " + conns,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in protocol.IntrospectInput) (*mcp.CallToolResult, any, error) {
		call := startCall(traces.of(req.Session), protocol.ToolIntrospect, in.Connection, in.TraceID, in.Question)
		sc, err := svc.Introspect(ctx, in.Connection)
		if err != nil {
			rec.Record(call.failed(err))
			return toolError(err, call.event.TraceID)
		}
		event := call.finished()
		tables := len(sc.Tables)
		event.Tables = &tables
		rec.Record(event)
		return nil, protocol.IntrospectOutput{TraceID: event.TraceID, Schema: sc}, nil
	})

	policy := svc.Policy()
	executeDesc := fmt.Sprintf("Validate and read-only-execute one SELECT query. This is the security boundary. "+
		"At most %d rows are returned; Truncated=true means the query produced more, so aggregate or filter. "+
		"An integer or numeric with more than 15 significant digits arrives as a string, so no digit is lost. "+
		"The database stops a query after %v. A failure returns error.code, error.retryable, and error.hint: "+
		"rewrite the query only when retryable is true. %s %s", policy.RowCap, policy.StatementTimeout, traceUsage, conns)
	mcp.AddTool(s, &mcp.Tool{
		Name:        protocol.ToolValidateAndExecute,
		Description: executeDesc,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in protocol.ValidateAndExecuteInput) (*mcp.CallToolResult, any, error) {
		call := startCall(traces.of(req.Session), protocol.ToolValidateAndExecute, in.Connection, in.TraceID, in.Question)
		call.event.Query = in.Query
		res, err := svc.ValidateAndExecute(ctx, in.Connection, in.Query)
		if err != nil {
			rec.Record(call.failed(err))
			return toolError(err, call.event.TraceID)
		}
		event := call.finished()
		rows := len(res.Rows)
		event.Rows = &rows
		event.Truncated = res.Truncated
		event.Columns = res.Columns
		event.Preview = res.Rows[:min(len(res.Rows), trace.PreviewRows)]
		rec.Record(event)
		return nil, protocol.ValidateAndExecuteOutput{TraceID: event.TraceID, ElapsedMS: event.ElapsedMS, Result: res}, nil
	})

	return s
}

// traceUsage tells the host how to keep one question in one trace.
const traceUsage = "Send the user's question as `question` on the first call for a question; " +
	"every result returns a `trace_id`: pass it as `trace_id` on later calls for the same question."

// sessionTraces keeps one question → trace ID memory per host session. Under
// stdio a process serves one session; under `serve` many hosts share the
// server, and each must keep its own traces even when they ask the same words.
type sessionTraces struct {
	mu       sync.Mutex
	sessions map[*mcp.ServerSession]*trace.Questions
}

// of returns the memory for session, creating it on first use and dropping it
// when the session ends, so a long-running server does not accumulate them.
func (t *sessionTraces) of(session *mcp.ServerSession) *trace.Questions {
	if session == nil { // the SDK always sets one; without it, share nothing
		return &trace.Questions{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if questions, ok := t.sessions[session]; ok {
		return questions
	}
	if t.sessions == nil {
		t.sessions = map[*mcp.ServerSession]*trace.Questions{}
	}
	questions := &trace.Questions{}
	t.sessions[session] = questions
	go t.forgetWhenDone(session)
	return questions
}

func (t *sessionTraces) forgetWhenDone(session *mcp.ServerSession) {
	_ = session.Wait()
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.sessions, session)
}

// call is one tool call being recorded.
type call struct {
	start time.Time
	event trace.Event
}

// startCall applies the trace ID contract and starts the clock.
func startCall(questions *trace.Questions, tool, connection, traceID, question string) *call {
	now := time.Now()
	id, orphaned := questions.Resolve(traceID, question, now)
	return &call{start: now, event: trace.Event{
		Time:       now,
		TraceID:    id,
		Orphaned:   orphaned,
		Tool:       tool,
		Connection: connection,
		Question:   question,
	}}
}

func (c *call) finished() trace.Event {
	c.event.ElapsedMS = time.Since(c.start).Milliseconds()
	c.event.Status = "ok"
	return c.event
}

func (c *call) failed(err error) trace.Event {
	event := c.finished()
	event.Status = "error"
	if qe, ok := connector.AsQueryError(err); ok {
		event.Status = string(qe.Code)
	}
	event.Error = err.Error()
	return event
}

// describeConnections renders the configured connections for tool descriptions,
// so a host can pick one without an extra round trip.
func describeConnections(conns []ConnectionInfo) string {
	parts := make([]string, len(conns))
	for i, c := range conns {
		parts[i] = fmt.Sprintf("%q (%s", c.Name, c.Dialect)
		if c.Description != "" {
			parts[i] += ": " + c.Description
		}
		parts[i] += ")"
	}
	return "Connections: " + strings.Join(parts, "; ") + "."
}

// toolError reports a classified query failure as structured JSON with IsError
// set, so a host model sees the code, retryability, hint, and the trace ID to
// pass back, rather than a bare driver message. Unclassified errors (bad
// connection name, missing secret) stay plain.
func toolError(err error, traceID string) (*mcp.CallToolResult, any, error) {
	qe, ok := connector.AsQueryError(err)
	if !ok {
		return nil, nil, err
	}
	return &mcp.CallToolResult{IsError: true}, protocol.ErrorOutput{TraceID: traceID, Error: protocol.ToolError{
		Code:      string(qe.Code),
		Message:   qe.Error(),
		Retryable: qe.Retryable(),
		Hint:      qe.Hint(),
		ElapsedMS: qe.Elapsed.Milliseconds(),
		TimeoutMS: qe.Timeout.Milliseconds(),
	}}, nil
}
