package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"querylynx/internal/config"
	"querylynx/internal/executor"
	"querylynx/internal/secret"
)

// prompter asks the user for input. Secrets are read without echo when stdin
// is a terminal; otherwise every answer is one line of stdin, for scripts.
type prompter struct {
	in       *bufio.Reader
	out      io.Writer
	terminal bool
}

func newPrompter() *prompter {
	return &prompter{
		in:       bufio.NewReader(os.Stdin),
		out:      os.Stdout,
		terminal: term.IsTerminal(int(os.Stdin.Fd())),
	}
}

// line asks a question and returns the trimmed answer.
func (p *prompter) line(question string) (string, error) {
	fmt.Fprint(p.out, question)
	answer, err := p.in.ReadString('\n')
	if err != nil && (err != io.EOF || answer == "") {
		return "", err
	}
	return strings.TrimSpace(answer), nil
}

// secret asks for a value without echoing it to the screen.
func (p *prompter) secret(question string) (string, error) {
	if !p.terminal {
		return p.line(question)
	}
	fmt.Fprint(p.out, question)
	raw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(p.out)
	return strings.TrimSpace(string(raw)), err
}

// confirm asks a yes/no question; an empty answer takes the default.
func (p *prompter) confirm(question string, defaultYes bool) (bool, error) {
	choices := " [y/N] "
	if defaultYes {
		choices = " [Y/n] "
	}
	answer, err := p.line(question + choices)
	if err != nil {
		return false, err
	}
	if answer == "" {
		return defaultYes, nil
	}
	return strings.HasPrefix(strings.ToLower(answer), "y"), nil
}

// runConnect adds or replaces one connection: the password goes to the OS
// keychain, the rest of the connection string to the config file. Nothing is
// saved until the connection works.
func runConnect(args []string) int {
	fs, configPath := newFlags("connect")
	noRegister := fs.Bool("no-register", false, "do not offer to register QueryLynx with Claude Code or Codex")
	if fs.Parse(args) != nil {
		return 2
	}
	if fs.NArg() != 1 || !config.ValidName(fs.Arg(0)) {
		fmt.Fprintln(os.Stderr, "usage: querylynx connect [--config PATH] [--no-register] NAME  (NAME: lowercase letters, digits, '-' and '_')")
		return 2
	}
	name := fs.Arg(0)
	p := newPrompter()
	if err := connect(context.Background(), p, *configPath, name, secret.Keychain()); err != nil {
		fmt.Fprintf(os.Stderr, "querylynx connect: %v\n", err)
		return 1
	}
	if !*noRegister {
		registerHosts(p, *configPath)
	}
	return 0
}

func connect(ctx context.Context, p *prompter, configPath, name string, store secret.Store) error {
	path, err := resolveConfigPath(configPath)
	if err != nil {
		return err
	}
	cfg, err := config.LoadForEdit(path)
	if err != nil {
		return err
	}

	pasted, err := p.secret(fmt.Sprintf("Paste the connection string for %q (hidden): ", name))
	if err != nil {
		return err
	}
	dsn, password, err := config.SplitPassword(pasted)
	if err != nil {
		return err
	}
	if password == "" {
		if password, err = p.secret("Password (hidden; press Enter if the database needs none): "); err != nil {
			return err
		}
	}
	description := cfg.Connections[name].Description
	question := "Describe this database for the agent (optional): "
	if description != "" {
		question = fmt.Sprintf("Describe this database for the agent (Enter keeps %q): ", description)
	}
	if answer, err := p.line(question); err != nil {
		return err
	} else if answer != "" {
		description = answer
	}

	conn := config.Connection{DSN: dsn, Description: description}
	if password != "" {
		conn.PasswordFrom = config.PasswordFromKeychain
	}

	// Check the connection with the password held in memory only.
	candidate := config.Config{Path: path, Connections: map[string]config.Connection{name: conn}}
	policy, err := policyFromEnv()
	if err != nil {
		return err
	}
	svc := executor.NewService(policy, candidate).WithSecrets(secret.Memory{name: password})
	defer svc.Close()
	fmt.Fprintln(p.out, "\nChecking the connection before saving anything...")
	passed, canWrite := checkConnection(ctx, p.out, svc, name)
	if !passed {
		return errors.New("the connection check failed; nothing was saved")
	}
	if canWrite {
		fmt.Fprint(p.out, readOnlyRoleHint)
		save, err := p.confirm("Save this connection anyway?", false)
		if err != nil {
			return err
		}
		if !save {
			return errors.New("nothing was saved; connect again with a read-only role")
		}
	}

	if password != "" {
		if err := store.Set(name, password); err != nil {
			if errors.Is(err, secret.ErrUnsupported) {
				return fmt.Errorf("%w: put the whole connection string in an environment variable and name it in dsn_env, or use ~/.pgpass", err)
			}
			return err
		}
	}
	if cfg.Connections == nil {
		cfg.Connections = map[string]config.Connection{}
	}
	cfg.Connections[name] = conn
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Fprintf(p.out, "\nSaved %q to %s (no password in it).\n", name, path)
	if password != "" {
		fmt.Fprintln(p.out, "The password is in the macOS keychain, readable only by this querylynx binary.")
	}
	return nil
}

const readOnlyRoleHint = `
QueryLynx runs every query read-only, but a role that cannot write is a second
guarantee. To create one, run as the database owner (choose your own password):

  CREATE ROLE querylynx_reader LOGIN PASSWORD '...';
  GRANT USAGE ON SCHEMA public TO querylynx_reader;
  GRANT SELECT ON ALL TABLES IN SCHEMA public TO querylynx_reader;

`

// runDisconnect removes a connection from the config file and its password
// from the keychain. Host registrations stay: they serve every connection.
func runDisconnect(args []string) int {
	fs, configPath := newFlags("disconnect")
	if fs.Parse(args) != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: querylynx disconnect [--config PATH] NAME")
		return 2
	}
	if err := disconnect(os.Stdout, *configPath, fs.Arg(0), secret.Keychain()); err != nil {
		fmt.Fprintf(os.Stderr, "querylynx disconnect: %v\n", err)
		return 1
	}
	return 0
}

func disconnect(out io.Writer, configPath, name string, store secret.Store) error {
	path, err := resolveConfigPath(configPath)
	if err != nil {
		return err
	}
	cfg, err := config.LoadForEdit(path)
	if err != nil {
		return err
	}
	conn, ok := cfg.Connections[name]
	if !ok {
		return fmt.Errorf("no connection %q in %s", name, path)
	}
	if conn.PasswordFrom == config.PasswordFromKeychain {
		if err := store.Delete(name); err != nil && !errors.Is(err, secret.ErrNotFound) {
			return err
		}
	}
	delete(cfg.Connections, name)
	if len(cfg.Connections) == 0 {
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Removed %q from %s", name, path)
	if conn.PasswordFrom == config.PasswordFromKeychain {
		fmt.Fprint(out, " and its password from the keychain")
	}
	fmt.Fprintln(out, ".")
	return nil
}

// resolveConfigPath returns the --config value, or the default config path.
func resolveConfigPath(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	return config.DefaultPath()
}
