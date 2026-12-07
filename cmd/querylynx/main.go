// Command querylynx gives an AI agent read-only, policy-enforced access to the
// databases named in a local configuration file.
//
//	querylynx mcp      serve MCP over stdio; a host agent (Claude Code, Codex) launches this
//	querylynx serve    serve MCP over Streamable HTTP on a loopback address
//	querylynx connect  add a database: password to the OS keychain (or an owner-only file), the rest to the config file
//	querylynx disconnect remove a database and its stored password
//	querylynx doctor   check each configured connection and its role
//	querylynx ask      ask questions with the built-in pipeline and your own LLM key
//
// In mcp mode stdout carries MCP protocol messages only; logs go to stderr.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"querylynx/internal/config"
	"querylynx/internal/connector"
	"querylynx/internal/executor"
	"querylynx/internal/trace"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `querylynx: trustworthy database answers for the agent you already use.

Usage:
  querylynx connect [--config PATH] [--password-store keychain|file] [--no-register] NAME
                                                  add or replace a database connection; the
                                                  password goes to the OS keychain, or to
                                                  an owner-only file where there is none
  querylynx connect [--config PATH] --description TEXT NAME
                                                  change only a connection's description
  querylynx disconnect [--config PATH] NAME       remove a connection and its stored password
  querylynx mcp    [--config PATH]                 serve MCP over stdio (launched by a host agent)
  querylynx serve  [--config PATH] [--addr ADDR]   serve MCP over Streamable HTTP
  querylynx doctor [--config PATH] [NAME ...]      check connections and their roles
  querylynx ask    [--config PATH] [--connection NAME]
                                                  ask with the built-in pipeline (needs an LLM key)
  querylynx version

The config file defaults to $QUERYLYNX_CONFIG, else $XDG_CONFIG_HOME/querylynx/config.json,
else ~/.config/querylynx/config.json. QUERYLYNX_STATEMENT_TIMEOUT and
QUERYLYNX_DISCOVERY_TIMEOUT override the 30s defaults (Go durations in whole
milliseconds, at least 1ms, e.g. 45s or 500ms).

mcp and serve record every tool call. Follow them live with:
  tail -f ~/Library/Logs/querylynx/querylynx.log    (macOS; QUERYLYNX_LOG_DIR overrides the folder)
Daily JSONL traces, kept 30 days, are in the traces/ folder beside it.
`

func main() {
	// Every diagnostic goes to stderr: in mcp mode stdout belongs to the protocol.
	log.SetOutput(os.Stderr)
	log.SetFlags(0)
	log.SetPrefix("querylynx: ")
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "mcp":
		return runMCP(rest)
	case "serve":
		return runServe(rest)
	case "connect":
		return runConnect(rest)
	case "disconnect":
		return runDisconnect(rest)
	case "doctor":
		return runDoctor(rest)
	case "ask":
		return runAsk(rest)
	case "version", "--version":
		fmt.Println(version)
		return 0
	case "help", "-h", "--help":
		fmt.Print(usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "querylynx: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
}

// newFlags returns a subcommand's flag set with the shared --config flag.
func newFlags(name string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("querylynx "+name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	path := fs.String("config", "", "configuration file (default: see querylynx help)")
	return fs, path
}

// openService loads the configuration and policy into an executor Service.
// Connections open on first use, so this does not touch the network.
func openService(configPath string) (*executor.Service, config.Config, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, cfg, err
	}
	policy, err := policyFromEnv()
	if err != nil {
		return nil, cfg, err
	}
	return executor.NewService(policy, cfg), cfg, nil
}

func runMCP(args []string) int {
	fs, configPath := newFlags("mcp")
	if fs.Parse(args) != nil {
		return 2
	}
	svc, cfg, err := openService(*configPath)
	if err != nil {
		log.Print(err)
		return 1
	}
	defer svc.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rec := openRecorder()
	logStart("stdio", cfg, svc, rec)
	err = executor.NewMCPServer(svc, rec).Run(ctx, &mcp.StdioTransport{})
	// The host ends a session by closing stdin or signaling the process.
	if err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
		log.Printf("mcp: %v", err)
		return 1
	}
	return 0
}

func runServe(args []string) int {
	fs, configPath := newFlags("serve")
	addr := fs.String("addr", "127.0.0.1:8081", "listen address; keep it on loopback, as the server has no authentication")
	if fs.Parse(args) != nil {
		return 2
	}
	svc, cfg, err := openService(*configPath)
	if err != nil {
		log.Print(err)
		return 1
	}
	defer svc.Close()

	rec := openRecorder()
	server := executor.NewMCPServer(svc, rec)
	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if host, _, err := net.SplitHostPort(*addr); err == nil {
		if ip := net.ParseIP(host); host == "" || (ip != nil && !ip.IsLoopback()) {
			log.Printf("warning: %s is reachable from other machines and the server has no authentication", *addr)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()
	logStart("http://"+*addr, cfg, svc, rec)
	if err := httpServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Printf("serve: %v", err)
		return 1
	}
	return 0
}

func logStart(transport string, cfg config.Config, svc *executor.Service, rec *trace.Recorder) {
	p := svc.Policy()
	log.Printf("%s serving MCP over %s; config %s; connections %v; statement timeout %v, discovery timeout %v, row cap %d",
		version, transport, cfg.Path, cfg.Names(), p.StatementTimeout, p.DiscoveryTimeout, p.RowCap)
	if rec != nil {
		log.Printf("recording tool calls; follow them with: tail -f %s", rec.TextLogPath())
	}
}

// openRecorder opens the trace log directory. Recording is best effort: if the
// directory cannot be used, the server still runs and says why on stderr.
func openRecorder() *trace.Recorder {
	dir, err := trace.DefaultDir()
	if err == nil {
		var rec *trace.Recorder
		if rec, err = trace.Open(dir, func(err error) { log.Print(err) }); err == nil {
			return rec
		}
	}
	log.Printf("not recording tool calls: %v", err)
	return nil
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
	if err := p.WithDefaults().Validate(); err != nil {
		return p, fmt.Errorf("QUERYLYNX_STATEMENT_TIMEOUT / QUERYLYNX_DISCOVERY_TIMEOUT: %w", err)
	}
	return p, nil
}
