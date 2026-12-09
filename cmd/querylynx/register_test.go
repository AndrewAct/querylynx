package main

import (
	"slices"
	"strings"
	"testing"
)

// TestRegistrationsCarryNoEnvironment: the command that registers QueryLynx
// with each host passes no environment values, so the host's settings never
// hold a connection string or password; after "--" it runs exactly this
// binary with the given arguments.
func TestRegistrationsCarryNoEnvironment(t *testing.T) {
	const command = "/opt/querylynx/bin/querylynx"
	args := []string{"mcp", "--config", "/home/me/querylynx.json"}
	for _, h := range hosts {
		argv := h.add(command, args)
		separator := slices.Index(argv, "--")
		if separator < 0 {
			t.Errorf("%s: %q has no -- before the server command", h.name, argv)
			continue
		}
		for _, option := range argv[:separator] {
			if option == "-e" || strings.HasPrefix(option, "--env") || strings.Contains(option, "=") {
				t.Errorf("%s: %q passes environment values (%q)", h.name, argv, option)
			}
		}
		if want := append([]string{command}, args...); !slices.Equal(argv[separator+1:], want) {
			t.Errorf("%s: runs %q, want %q", h.name, argv[separator+1:], want)
		}
	}
}
