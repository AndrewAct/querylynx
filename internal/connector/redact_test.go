package connector

import (
	"errors"
	"strings"
	"testing"
)

func TestRedactSecretsRemovesEveryPasswordForm(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		text    string // a message a driver might produce
		secrets []string
	}{
		{
			name:    "uri user info, printed decoded and encoded",
			dsn:     "postgres://reader:p%2Fss%40word@db:5432/fleet",
			text:    "auth failed for p/ss@word; dsn postgres://reader:p%2Fss%40word@db:5432/fleet",
			secrets: []string{"p/ss@word", "p%2Fss%40word"},
		},
		{
			name:    "uri query parameter",
			dsn:     "postgres://reader@db/fleet?sslmode=require&password=Query%21Secret",
			text:    "cannot parse `postgres://reader@db/fleet?sslmode=require&password=Query%21Secret`: Query!Secret",
			secrets: []string{"Query!Secret", "Query%21Secret"},
		},
		{
			name:    "key=value quoted, with an escaped quote",
			dsn:     `host=db user=reader password='it\'s secret' sslmode=require`,
			text:    `cannot parse host=db password='it\'s secret' (it's secret)`,
			secrets: []string{`it\'s secret`, "it's secret"},
		},
		{
			name:    "key=value bare",
			dsn:     "host=db user=reader password=BareSecret",
			text:    "cannot parse host=db user=reader password=BareSecret",
			secrets: []string{"BareSecret"},
		},
		{
			name:    "uri that url.Parse rejects",
			dsn:     "postgres://reader:Bad%zzSecret@db/fleet",
			text:    "invalid URL escape in postgres://reader:Bad%zzSecret@db/fleet",
			secrets: []string{"Bad%zzSecret"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := RedactSecrets(c.text, c.dsn)
			for _, secret := range c.secrets {
				if strings.Contains(got, secret) {
					t.Errorf("redacted text still contains %q: %s", secret, got)
				}
			}
			if !strings.Contains(got, redacted) {
				t.Errorf("redacted text has no %q marker: %s", redacted, got)
			}
		})
	}
}

func TestRedactSecretsKeepsTextWithoutPassword(t *testing.T) {
	const text = "failed to connect to `user=reader database=fleet`: connection refused"
	if got := RedactSecrets(text, "postgres://reader@db/fleet"); got != text {
		t.Errorf("text changed without a password: %s", got)
	}
}

func TestRedactErrorDropsTheOriginalChain(t *testing.T) {
	original := errors.New("cannot parse password=Chained")
	err := RedactError(original, "host=db password=Chained")
	if strings.Contains(err.Error(), "Chained") {
		t.Errorf("message leaks the password: %s", err)
	}
	if errors.Unwrap(err) != nil || errors.Is(err, original) {
		t.Error("redacted error still exposes the original through Unwrap")
	}
	if RedactError(nil, "host=db password=x") != nil {
		t.Error("nil error should stay nil")
	}
}
