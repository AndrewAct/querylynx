package main

import (
	"strings"
	"testing"
)

// A sub-millisecond timeout passes time.ParseDuration and is positive, but the
// database would read it as 0 and disable the timeout. It must fail at startup.
func TestPolicyFromEnvRejectsTimeoutsTheDatabaseCannotApply(t *testing.T) {
	for _, raw := range []string{"500us", "1.5ms", "0s", "-1s", "soon"} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("QUERYLYNX_STATEMENT_TIMEOUT", raw)
			if _, err := policyFromEnv(); err == nil || !strings.Contains(err.Error(), "QUERYLYNX_STATEMENT_TIMEOUT") {
				t.Errorf("error %v, want one naming QUERYLYNX_STATEMENT_TIMEOUT", err)
			}
		})
	}
}

func TestPolicyFromEnvAcceptsWholeMilliseconds(t *testing.T) {
	t.Setenv("QUERYLYNX_STATEMENT_TIMEOUT", "250ms")
	t.Setenv("QUERYLYNX_DISCOVERY_TIMEOUT", "45s")
	p, err := policyFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if p.StatementTimeout.String() != "250ms" || p.DiscoveryTimeout.String() != "45s" {
		t.Errorf("policy %+v", p)
	}
}
