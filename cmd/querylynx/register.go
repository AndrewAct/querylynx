package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// serverName is the name QueryLynx registers under in every host.
const serverName = "querylynx"

// registration is what a host has stored for the querylynx server. It never
// holds environment values: those may include a connection string with a password.
type registration struct {
	scope   string // Claude Code: local, user, or project; Codex: global
	command string
	args    string // space-joined, for comparison and display
	hasEnv  bool   // the host stores environment values for the server
}

// host is an agent QueryLynx can register with, driven through its own CLI.
type host struct {
	name   string // shown to the user
	binary string
	// inspect returns the current registration; found is false when there is none.
	inspect func(binary string) (reg registration, found bool, err error)
	add     func(command string, args []string) []string
	// remove returns the arguments that remove reg, or nil when QueryLynx should
	// not remove it (a project's shared .mcp.json).
	remove func(reg registration) []string
}

var hosts = []host{
	{
		name:    "Claude Code",
		binary:  "claude",
		inspect: inspectClaude,
		add: func(command string, args []string) []string {
			return append([]string{"mcp", "add", "-s", "user", serverName, "--", command}, args...)
		},
		remove: func(reg registration) []string {
			if reg.scope == "project" {
				return nil
			}
			return []string{"mcp", "remove", serverName, "-s", reg.scope}
		},
	},
	{
		name:    "Codex",
		binary:  "codex",
		inspect: inspectCodex,
		add: func(command string, args []string) []string {
			return append([]string{"mcp", "add", serverName, "--", command}, args...)
		},
		remove: func(registration) []string { return []string{"mcp", "remove", serverName} },
	},
}

// registerHosts offers to register this binary with each installed host. The
// registration holds no secret: `querylynx mcp` reads the config file and the
// password store itself. configFlag is the --config value, passed on only when set.
func registerHosts(p *prompter, configFlag string) {
	command, err := os.Executable()
	if err == nil {
		command, err = filepath.EvalSymlinks(command)
	}
	if err != nil {
		fmt.Fprintf(p.out, "\nCannot locate this querylynx binary (%v); register it by hand (see README).\n", err)
		return
	}
	args := []string{"mcp"}
	if configFlag != "" {
		absolute, err := filepath.Abs(configFlag)
		if err == nil {
			configFlag = absolute
		}
		args = append(args, "--config", configFlag)
	}
	want := registration{command: command, args: strings.Join(args, " ")}

	fmt.Fprintln(p.out)
	for _, h := range hosts {
		registerHost(p, h, want, args)
	}
}

func registerHost(p *prompter, h host, want registration, args []string) {
	if _, err := exec.LookPath(h.binary); err != nil {
		fmt.Fprintf(p.out, "%s: not installed, skipped.\n", h.name)
		return
	}
	addArgs := h.add(want.command, args)
	reg, found, err := h.inspect(h.binary)
	if err != nil {
		fmt.Fprintf(p.out, "%s: could not read its MCP settings (%v). To register by hand, run:\n  %s\n", h.name, err, display(h.binary, addArgs))
		return
	}

	var steps [][]string
	switch {
	case !found:
		steps = [][]string{addArgs}
		fmt.Fprintf(p.out, "%s: QueryLynx is not registered.\n", h.name)
	case reg.command == want.command && reg.args == want.args && !reg.hasEnv:
		fmt.Fprintf(p.out, "%s: already registered; new connections appear in its next session.\n", h.name)
		return
	default:
		fmt.Fprintf(p.out, "%s: a querylynx server is registered (%s scope) that runs %q", h.name, reg.scope, reg.command+" "+reg.args)
		if reg.hasEnv {
			fmt.Fprint(p.out, ", and its settings store environment values, possibly a password")
		}
		fmt.Fprintln(p.out, ".")
		removeArgs := h.remove(reg)
		if removeArgs == nil {
			fmt.Fprintf(p.out, "  It comes from a project's .mcp.json; edit that file to run %q.\n", want.command+" "+want.args)
			return
		}
		steps = [][]string{removeArgs, addArgs}
	}

	fmt.Fprintln(p.out, "  This will run:")
	for _, step := range steps {
		fmt.Fprintf(p.out, "    %s\n", display(h.binary, step))
	}
	if !p.terminal {
		fmt.Fprintln(p.out, "  Not a terminal, so nothing was run; run those commands yourself.")
		return
	}
	ok, err := p.confirm("  Go ahead?", true)
	if err != nil || !ok {
		fmt.Fprintln(p.out, "  Skipped.")
		return
	}
	for _, step := range steps {
		// Output is not shown: a host may echo the settings it removes.
		if err := exec.Command(h.binary, step...).Run(); err != nil {
			fmt.Fprintf(p.out, "  %s failed: %v\n", display(h.binary, step), err)
			return
		}
	}
	fmt.Fprintf(p.out, "  Registered. Start a new %s session to load QueryLynx.\n", h.name)
}

// inspectClaude reads `claude mcp get querylynx`, which prints the settings of
// the registration that applies in the current folder. Its output can include
// environment values; only the scope, command, and arguments are kept.
func inspectClaude(binary string) (registration, bool, error) {
	out, err := exec.Command(binary, "mcp", "get", serverName).Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return registration{}, false, nil
	}
	if err != nil {
		return registration{}, false, err
	}
	reg, err := parseClaudeGet(string(out))
	return reg, err == nil, err
}

// parseClaudeGet keeps the scope, command, and arguments from `claude mcp get`
// output, and only whether its Environment section lists any values, never the
// values. Claude Code prints the Environment header even when it is empty.
func parseClaudeGet(out string) (registration, error) {
	var reg registration
	inEnvironment := false
	for _, line := range strings.Split(out, "\n") {
		if inEnvironment {
			// One NAME=value line per variable; a blank line ends the section.
			if strings.TrimSpace(line) == "" {
				inEnvironment = false
			} else {
				reg.hasEnv = true
			}
			continue
		}
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "Scope":
			// "User config (available in all your projects)" -> "user"
			reg.scope = strings.ToLower(strings.Fields(value + " ?")[0])
		case "Command":
			reg.command = value
		case "Args":
			reg.args = value
		case "Environment":
			inEnvironment = true
		}
	}
	if reg.command == "" {
		return registration{}, errors.New("unrecognized `claude mcp get` output")
	}
	return reg, nil
}

// inspectCodex reads `codex mcp get querylynx --json`. The JSON includes
// environment values in clear text; only their presence is kept.
func inspectCodex(binary string) (registration, bool, error) {
	out, err := exec.Command(binary, "mcp", "get", serverName, "--json").Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return registration{}, false, nil
	}
	if err != nil {
		return registration{}, false, err
	}
	var settings struct {
		Transport struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"transport"`
	}
	if err := json.Unmarshal(out, &settings); err != nil {
		return registration{}, false, errors.New("unrecognized `codex mcp get --json` output")
	}
	return registration{
		scope:   "global",
		command: settings.Transport.Command,
		args:    strings.Join(settings.Transport.Args, " "),
		hasEnv:  len(settings.Transport.Env) > 0,
	}, true, nil
}

// display renders a command line for the user, quoting arguments with spaces.
func display(binary string, args []string) string {
	parts := []string{binary}
	for _, arg := range args {
		if strings.ContainsAny(arg, " \t'\"") {
			arg = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
		parts = append(parts, arg)
	}
	return strings.Join(parts, " ")
}
