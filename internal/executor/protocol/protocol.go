// Package protocol defines the wire DTOs and tool names shared between the MCP
// Executor server (internal/executor) and the agent-side client
// (internal/executorclient). It deliberately has no database imports (no pgx),
// so the agent binary that imports it stays free of DB driver dependencies.
package protocol

import (
	"querylynx/internal/connector"
	"querylynx/internal/schema"
)

// Server identity advertised over MCP.
const (
	ServerName    = "querylynx"
	ServerVersion = "0.1.0"
)

// Tool names exposed by the Executor MCP server. Connections come from the
// local configuration; no tool opens one from a connection string.
const (
	ToolIntrospect         = "introspect"
	ToolValidateAndExecute = "validate_and_execute"
)

// Tracing fields shared by every tool input. The server mints a trace ID on the
// first call that carries a question and returns it in every result; the host
// passes it back so the calls answering one question are recorded together.
// IntrospectInput names the connection to introspect.
type IntrospectInput struct {
	Connection string `json:"connection" jsonschema:"name of a configured connection"`
	Question   string `json:"question,omitempty" jsonschema:"the user's question in their words; send it on the first call for a question"`
	TraceID    string `json:"trace_id,omitempty" jsonschema:"trace_id from an earlier result for the same question; omit it on the first call"`
}

// IntrospectOutput carries the dialect-neutral schema.
type IntrospectOutput struct {
	TraceID string        `json:"trace_id"`
	Schema  schema.Schema `json:"schema"`
}

// ValidateAndExecuteInput is a query to validate and read-only-execute.
type ValidateAndExecuteInput struct {
	Connection string `json:"connection" jsonschema:"name of a configured connection"`
	Query      string `json:"query" jsonschema:"the SQL query to validate and execute"`
	Question   string `json:"question,omitempty" jsonschema:"the user's question in their words; send it on the first call for a question"`
	TraceID    string `json:"trace_id,omitempty" jsonschema:"trace_id from an earlier result for the same question; omit it on the first call"`
}

// ValidateAndExecuteOutput carries the query result.
type ValidateAndExecuteOutput struct {
	TraceID   string           `json:"trace_id"`
	ElapsedMS int64            `json:"elapsed_ms"`
	Result    connector.Result `json:"result"`
}

// ErrorOutput is the structured body of a failed tool call (IsError set). Hosts
// read it as JSON text; executorclient decodes it into a *ToolError.
type ErrorOutput struct {
	TraceID string    `json:"trace_id,omitempty"`
	Error   ToolError `json:"error"`
}

// ToolError describes a classified failure so the caller can decide whether to
// rewrite the query, stop, or tell the user what limit applied.
type ToolError struct {
	Code      string `json:"code" jsonschema:"timeout, canceled, rejected, read_only_violation, query_error, or connection_error"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable" jsonschema:"true when a corrected query is likely to succeed"`
	Hint      string `json:"hint,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms,omitempty"`
	TimeoutMS int64  `json:"timeout_ms,omitempty"`
}

func (e *ToolError) Error() string { return e.Code + ": " + e.Message }
