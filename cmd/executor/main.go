// Command executor is the QueryLynx MCP Executor: a standalone MCP server that
// owns database connections and enforces the read-only security boundary. The
// agent connects to it as an MCP client over Streamable HTTP.
//
//	Start it:  make run-executor   (or: go run ./cmd/executor)
//	Listens on EXECUTOR_ADDR (default :8081).
//	QUERYLYNX_STATEMENT_TIMEOUT and QUERYLYNX_DISCOVERY_TIMEOUT override the
//	execution policy defaults (Go durations, e.g. 45s).
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"querylynx/internal/connector"
	"querylynx/internal/executor"
)

func main() {
	addr := os.Getenv("EXECUTOR_ADDR")
	if addr == "" {
		addr = ":8081"
	}

	policy, err := policyFromEnv()
	if err != nil {
		log.Fatalf("executor: %v", err)
	}
	svc := executor.NewService(policy)
	policy = svc.Policy()
	server := executor.NewMCPServer(svc)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)

	log.Printf("querylynx executor (MCP, Streamable HTTP) listening on %s; statement timeout %v, discovery timeout %v, row cap %d",
		addr, policy.StatementTimeout, policy.DiscoveryTimeout, policy.RowCap)
	if err := http.ListenAndServe(addr, handler); err != nil {
		log.Fatalf("executor: %v", err)
	}
}

// policyFromEnv reads optional policy overrides; unset values keep defaults.
func policyFromEnv() (connector.ExecutionPolicy, error) {
	var p connector.ExecutionPolicy
	for _, v := range []struct {
		name string
		dst  *time.Duration
	}{
		{"QUERYLYNX_STATEMENT_TIMEOUT", &p.StatementTimeout},
		{"QUERYLYNX_DISCOVERY_TIMEOUT", &p.DiscoveryTimeout},
	} {
		raw := os.Getenv(v.name)
		if raw == "" {
			continue
		}
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return p, fmt.Errorf("%s=%q: want a positive duration such as 45s", v.name, raw)
		}
		*v.dst = d
	}
	return p, nil
}
