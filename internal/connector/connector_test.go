package connector

import (
	"strings"
	"testing"
	"time"
)

// The database takes timeouts in whole milliseconds and reads 0 as "no
// timeout", so a value the database would round, disable, or reject must fail
// validation instead of silently changing the limit that applies.
func TestExecutionPolicyValidateTimeouts(t *testing.T) {
	cases := []struct {
		name    string
		timeout time.Duration
		wantErr string
	}{
		{"default", 0, ""},
		{"one millisecond", time.Millisecond, ""},
		{"thirty seconds", 30 * time.Second, ""},
		{"largest the database accepts", maxSessionTimeout, ""},
		{"rounds to zero, which disables the timeout", 500 * time.Microsecond, "at least 1ms"},
		{"fraction of a millisecond", 1500 * time.Microsecond, "whole number of milliseconds"},
		{"over the database maximum", maxSessionTimeout + time.Millisecond, "at most"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, p := range []ExecutionPolicy{
				{StatementTimeout: c.timeout},
				{DiscoveryTimeout: c.timeout},
			} {
				err := p.WithDefaults().Validate()
				if c.wantErr == "" && err != nil {
					t.Errorf("%+v: unexpected error %v", p, err)
				}
				if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
					t.Errorf("%+v: error %v, want one containing %q", p, err, c.wantErr)
				}
			}
		})
	}
}
