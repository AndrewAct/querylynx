// Package registry maps a dialect string to a concrete Connector. It lives in its
// own package (not in package connector) to avoid an import cycle: the dialect
// implementations import connector, so connector cannot import them back.
package registry

import (
	"context"
	"fmt"

	"querylynx/internal/connector"
	"querylynx/internal/connector/postgres"
)

// New opens a Connector for the given dialect. Adding a backend: implement the
// Connector interface under internal/connector/<name>/ and add a case here.
// See .claude/skills/add-connector/SKILL.md.
//
// Open errors reach the model through MCP tool results, and a driver may echo
// the connection string in them, so every password in cfg.DSN is removed here,
// once for all dialects.
func New(ctx context.Context, dialect string, cfg connector.Config) (connector.Connector, error) {
	c, err := open(ctx, dialect, cfg)
	if err != nil {
		return nil, connector.RedactError(err, cfg.DSN)
	}
	return c, nil
}

func open(ctx context.Context, dialect string, cfg connector.Config) (connector.Connector, error) {
	switch dialect {
	case "postgres", "postgresql":
		return postgres.New(ctx, cfg)
	case "mysql", "mariadb":
		return nil, fmt.Errorf("connector: dialect %q is coming soon", dialect)
	case "mongodb":
		return nil, fmt.Errorf("connector: dialect %q is coming soon", dialect)
	default:
		return nil, fmt.Errorf("connector: unknown dialect %q", dialect)
	}
}
