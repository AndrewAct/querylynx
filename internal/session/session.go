// Package session binds an LLM key and a configured database connection into a
// ready-to-query Pipeline for the built-in CLI. Secret hygiene is enforced by
// shape: the API key lives only inside the llm.Provider (an unexported field),
// and the connection string never reaches this package; it names a connection.
package session

import (
	"context"

	"querylynx/internal/agent"
	"querylynx/internal/agent/intent"
	"querylynx/internal/agent/sql"
	"querylynx/internal/executorclient"
	"querylynx/internal/llm"
	llmregistry "querylynx/internal/llm/registry"
	"querylynx/internal/rag"
	"querylynx/internal/schema"
)

// Session is one configured connection plus an LLM, ready to answer questions
// via Pipeline.
type Session struct {
	Connection string
	Dialect    string
	Schema     schema.Schema
	Pipeline   *agent.Pipeline
}

// Params is the session input. APIKey is consumed by the provider and not retained.
type Params struct {
	Provider   string
	APIKey     string
	ModelID    string
	Connection string // a name from the local configuration
	Dialect    string
}

// New builds the LLM provider, introspects the connection through the executor,
// and assembles a Pipeline.
func New(ctx context.Context, exec *executorclient.Client, p Params) (*Session, error) {
	provider, err := llmregistry.New(p.Provider, llm.Config{APIKey: p.APIKey, ModelID: p.ModelID})
	if err != nil {
		return nil, err
	}
	sc, err := exec.Introspect(ctx, p.Connection)
	if err != nil {
		return nil, err
	}
	return &Session{
		Connection: p.Connection,
		Dialect:    p.Dialect,
		Schema:     sc,
		Pipeline: &agent.Pipeline{
			Connection: p.Connection,
			Dialect:    p.Dialect,
			Schema:     sc,
			Intent:     intent.NewStub(),
			Router:     rag.NewLLMRouter(provider),
			Generator:  sql.NewGenerator(provider),
			Executor:   exec,
		},
	}, nil
}
