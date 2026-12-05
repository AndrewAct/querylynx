// Package executorclient is the agent-side handle to the MCP Executor. It speaks
// MCP (in process or over Streamable HTTP) and exposes typed methods that mirror the executor's tools,
// so the rest of the agent never deals with raw tool calls. It imports only the
// shared protocol DTOs — no pgx, no connector implementations.
package executorclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"querylynx/internal/connector"
	"querylynx/internal/executor/protocol"
	"querylynx/internal/schema"
)

// Client wraps a connected MCP client session to the executor.
type Client struct {
	session *mcp.ClientSession
}

// Dial connects to an executor's MCP endpoint over Streamable HTTP (for example
// `querylynx serve` at http://127.0.0.1:8081) and performs the initialize handshake.
func Dial(ctx context.Context, endpoint string) (*Client, error) {
	c, err := connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint})
	if err != nil {
		return nil, fmt.Errorf("executorclient: connect %s: %w", endpoint, err)
	}
	return c, nil
}

// InProcess connects to server over an in-memory MCP transport. The CLI uses it
// so its queries cross the same tool boundary as a host agent's, without a second process.
func InProcess(ctx context.Context, server *mcp.Server) (*Client, error) {
	clientT, serverT := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverT, nil); err != nil {
		return nil, fmt.Errorf("executorclient: start in-process server: %w", err)
	}
	return connect(ctx, clientT)
}

func connect(ctx context.Context, t mcp.Transport) (*Client, error) {
	c := mcp.NewClient(&mcp.Implementation{Name: "querylynx-agent", Version: protocol.ServerVersion}, nil)
	session, err := c.Connect(ctx, t, nil)
	if err != nil {
		return nil, err
	}
	return &Client{session: session}, nil
}

// Close ends the MCP session.
func (c *Client) Close() error { return c.session.Close() }

// Introspect returns the schema of a configured connection.
func (c *Client) Introspect(ctx context.Context, connection string) (schema.Schema, error) {
	out, err := call[protocol.IntrospectOutput](ctx, c, protocol.ToolIntrospect, protocol.IntrospectInput{Connection: connection})
	if err != nil {
		return schema.Schema{}, err
	}
	return out.Schema, nil
}

// ValidateAndExecute runs a query through the executor's security boundary.
func (c *Client) ValidateAndExecute(ctx context.Context, connection, query string) (connector.Result, error) {
	out, err := call[protocol.ValidateAndExecuteOutput](ctx, c, protocol.ToolValidateAndExecute, protocol.ValidateAndExecuteInput{
		Connection: connection, Query: query,
	})
	if err != nil {
		return connector.Result{}, err
	}
	return out.Result, nil
}

// call invokes a tool, surfaces tool-level errors (IsError) as Go errors, and
// decodes the structured JSON output into Out. A classified failure comes back
// as a *protocol.ToolError, so callers can check Retryable with errors.As.
func call[Out any](ctx context.Context, c *Client, name string, args any) (Out, error) {
	var out Out
	res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return out, fmt.Errorf("executorclient: call %s: %w", name, err)
	}
	if res.IsError {
		var failure protocol.ErrorOutput
		if decodeStructured(res, &failure) == nil && failure.Error.Code != "" {
			return out, &failure.Error
		}
		return out, fmt.Errorf("executor %s: %s", name, errorText(res))
	}
	if err := decodeStructured(res, &out); err != nil {
		return out, fmt.Errorf("executorclient: decode %s output: %w", name, err)
	}
	return out, nil
}

// decodeStructured pulls the tool's structured output into out. The SDK mirrors
// structured output into both StructuredContent (preferred) and a JSON TextContent.
func decodeStructured(res *mcp.CallToolResult, out any) error {
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, out)
	}
	for _, content := range res.Content {
		if tc, ok := content.(*mcp.TextContent); ok && tc.Text != "" {
			return json.Unmarshal([]byte(tc.Text), out)
		}
	}
	return errors.New("no structured content in tool result")
}

func errorText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, content := range res.Content {
		if tc, ok := content.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	if b.Len() == 0 {
		return "unknown executor error"
	}
	return b.String()
}
