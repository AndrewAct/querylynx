package agent_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"querylynx/internal/agent"
	"querylynx/internal/agent/intent"
	"querylynx/internal/agent/sql"
	"querylynx/internal/connector"
	"querylynx/internal/executor/protocol"
	"querylynx/internal/rag"
	"querylynx/internal/schema"
)

func TestPipelineRepairsSQL(t *testing.T) {
	const correct = "SELECT count(*) FROM vehicles"
	const badColumn = "SELECT missing_column FROM vehicles"
	const columnError = "column missing_column does not exist"

	responses := []struct {
		promptContains string
		output         string
	}{
		{"choose the minimal set of tables", `["vehicles"]`},
		{"How many vehicles?", "SELECT count(*) FROM missing_table"},
		{`table "missing_table" does not exist`, badColumn},
		{columnError, correct},
	}
	var generations int
	model := modelFunc(func(_ context.Context, prompt string) (string, error) {
		if generations >= len(responses) {
			t.Fatalf("unexpected model call %d", generations+1)
		}
		response := responses[generations]
		generations++
		if !strings.Contains(prompt, response.promptContains) {
			t.Errorf("model call %d did not include %q", generations, response.promptContains)
		}
		return response.output, nil
	})

	var executed []string
	exec := executorFunc(func(_ context.Context, connectionID, query string) (connector.Result, error) {
		if connectionID != "fleet" {
			t.Errorf("connection %q, want fleet", connectionID)
		}
		executed = append(executed, query)
		switch query {
		case badColumn:
			return connector.Result{}, errors.New(columnError)
		case correct:
			return connector.Result{Columns: []string{"count"}, Rows: [][]any{{int64(4)}}}, nil
		default:
			t.Fatalf("unexpected SQL passed to the executor: %q", query)
			return connector.Result{}, nil
		}
	})

	pipeline := &agent.Pipeline{
		ConnectionID: "fleet",
		Dialect:      "postgres",
		Schema:       schema.Schema{Tables: []schema.Table{{Name: "vehicles"}}},
		Intent:       intent.NewStub(),
		Router:       rag.NewLLMRouter(model),
		Generator:    sql.NewGenerator(model),
		Executor:     exec,
	}
	answer, err := pipeline.Run(t.Context(), "How many vehicles?")
	if err != nil {
		t.Fatal(err)
	}
	if answer.Attempts != 3 || answer.SQL != correct || generations != len(responses) {
		t.Errorf("attempts %d, final SQL %q, model calls %d", answer.Attempts, answer.SQL, generations)
	}
	if !slices.Equal(executed, []string{badColumn, correct}) {
		t.Errorf("executed SQL %q", executed)
	}
	if len(answer.Result.Rows) != 1 || len(answer.Result.Rows[0]) != 1 || answer.Result.Rows[0][0] != int64(4) {
		t.Errorf("unexpected result: %+v", answer.Result)
	}
	var failedStages []string
	for _, stage := range answer.Explainability.Stages {
		if stage.Status == "error" {
			failedStages = append(failedStages, stage.Name)
		}
	}
	if !slices.Equal(failedStages, []string{"validation", "execution"}) {
		t.Errorf("failed stages %q, want validation then execution", failedStages)
	}
}

func TestPipelineStopsOnNonRetryableError(t *testing.T) {
	const slow = "SELECT pg_sleep(60)"
	responses := []string{`["vehicles"]`, slow}
	var generations int
	model := modelFunc(func(_ context.Context, _ string) (string, error) {
		if generations >= len(responses) {
			t.Fatalf("unexpected model call %d: a timeout must not trigger regeneration", generations+1)
		}
		generations++
		return responses[generations-1], nil
	})
	var executions int
	exec := executorFunc(func(_ context.Context, _, _ string) (connector.Result, error) {
		executions++
		return connector.Result{}, &protocol.ToolError{Code: "timeout", Message: "stopped at 30s", Retryable: false}
	})

	pipeline := &agent.Pipeline{
		ConnectionID: "fleet",
		Dialect:      "postgres",
		Schema:       schema.Schema{Tables: []schema.Table{{Name: "vehicles"}}},
		Intent:       intent.NewStub(),
		Router:       rag.NewLLMRouter(model),
		Generator:    sql.NewGenerator(model),
		Executor:     exec,
	}
	answer, err := pipeline.Run(t.Context(), "How many vehicles?")
	var te *protocol.ToolError
	if !errors.As(err, &te) || te.Code != "timeout" {
		t.Fatalf("want the timeout ToolError, got %v", err)
	}
	if answer.Attempts != 1 || executions != 1 {
		t.Errorf("attempts %d, executions %d; want 1 each", answer.Attempts, executions)
	}
}

type modelFunc func(ctx context.Context, prompt string) (string, error)

func (f modelFunc) Generate(ctx context.Context, prompt string) (string, error) {
	return f(ctx, prompt)
}

type executorFunc func(ctx context.Context, connectionID, query string) (connector.Result, error)

func (f executorFunc) ValidateAndExecute(ctx context.Context, connectionID, query string) (connector.Result, error) {
	return f(ctx, connectionID, query)
}
