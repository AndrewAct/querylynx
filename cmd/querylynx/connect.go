package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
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

// runConnect adds or replaces one connection: the password goes to a password
// store (the OS keychain, else the QueryLynx password file), the rest of the
// connection string to the config file. Nothing is saved until the connection works.
// With --description it only changes an existing connection's description.
func runConnect(args []string) int {
	fs, configPath := newFlags("connect")
	storeFlag := fs.String("password-store", "", `where to keep the password: "keychain" (the default where available) or "file" (an owner-only file)`)
	noRegister := fs.Bool("no-register", false, "do not offer to register QueryLynx with Claude Code or Codex")
	description := fs.String("description", "", "change only the description of an existing connection, without its connection string")
	if fs.Parse(args) != nil {
		return 2
	}
	if fs.NArg() != 1 || !config.ValidName(fs.Arg(0)) {
		fmt.Fprintln(os.Stderr, "usage: querylynx connect [--config PATH] [--password-store keychain|file] [--no-register] NAME  (NAME: lowercase letters, digits, '-' and '_')")
		fmt.Fprintln(os.Stderr, `       querylynx connect [--config PATH] --description TEXT NAME`)
		return 2
	}

	// Changing a description needs no connection string, so it skips the paste,
	// the check, and the registration offer. A flag that only matters when
	// saving a password would be silently ignored, so it is refused instead.
	if flagWasSet(fs, "description") {
		if *storeFlag != "" {
			fmt.Fprintln(os.Stderr, "querylynx connect: --password-store needs the connection string; run connect without --description")
			return 2
		}
		if err := describe(os.Stdout, *configPath, fs.Arg(0), *description); err != nil {
			fmt.Fprintf(os.Stderr, "querylynx connect: %v\n", err)
			return 1
		}
		return 0
	}

	saveTo, err := choosePasswordStore(*storeFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "querylynx connect: %v\n", err)
		return 2
	}
	name := fs.Arg(0)
	p := newPrompter()
	stores := passwordStores{saveTo: saveTo, open: config.PasswordStore}
	if err := connect(context.Background(), p, *configPath, name, stores); err != nil {
		fmt.Fprintf(os.Stderr, "querylynx connect: %v\n", err)
		return 1
	}
	if !*noRegister {
		registerHosts(p, *configPath)
	}
	return 0
}

// choosePasswordStore returns the password_from value for a new password: the
// --password-store flag, else the keychain where this build can use one, else
// the password file.
func choosePasswordStore(flagValue string) (string, error) {
	switch flagValue {
	case "":
		if secret.KeychainSupported {
			return config.PasswordFromKeychain, nil
		}
		return config.PasswordFromFile, nil
	case config.PasswordFromKeychain:
		if !secret.KeychainSupported {
			return "", fmt.Errorf("%w; use --password-store file", secret.ErrUnsupported)
		}
		return config.PasswordFromKeychain, nil
	case config.PasswordFromFile:
		return config.PasswordFromFile, nil
	default:
		return "", fmt.Errorf("--password-store %q: want keychain or file", flagValue)
	}
}

// storeOpener opens the store a password_from value names; tests replace it.
type storeOpener func(from string) (secret.Store, error)

// passwordStores says where connect saves a new password (a password_from
// value) and how to open each store.
type passwordStores struct {
	saveTo string
	open   storeOpener
}

func connect(ctx context.Context, p *prompter, configPath, name string, stores passwordStores) error {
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
	description, err := askDescription(p, cfg.Connections[name].Description)
	if err != nil {
		return err
	}

	conn := config.Connection{DSN: dsn, Description: description}
	if password != "" {
		conn.PasswordFrom = stores.saveTo
	}

	// Check the connection with the password held in memory only.
	candidate := config.Config{Path: path, Connections: map[string]config.Connection{name: conn}}
	policy, err := policyFromEnv()
	if err != nil {
		return err
	}
	// The password is bound to its connection string for the check and the store.
	var bound string
	if password != "" {
		if bound, err = config.BindPassword(dsn, password); err != nil {
			return err
		}
	}
	svc := executor.NewService(policy, candidate).WithSecrets(secret.Memory{name: bound})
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
		if err := savePassword(stores, conn.PasswordFrom, name, bound); err != nil {
			return err
		}
	}
	previous, replacing := cfg.Connections[name]
	if cfg.Connections == nil {
		cfg.Connections = map[string]config.Connection{}
	}
	cfg.Connections[name] = conn
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Fprintf(p.out, "\nSaved %q to %s (no password in it).\n", name, path)
	if password != "" {
		fmt.Fprintf(p.out, "The password is in %s, %s.\n", storeName(conn.PasswordFrom), whoCanRead(conn.PasswordFrom))
	}
	// A password the connection no longer reads must not stay behind in the
	// store it came from.
	if replacing && previous.PasswordFrom != "" && previous.PasswordFrom != conn.PasswordFrom {
		forgetPassword(p.out, stores, previous.PasswordFrom, name)
	}
	return nil
}

// askDescription asks what the database holds; an empty answer keeps the
// current description. The current one gets a line of its own: inside the
// prompt it was easy to copy together with the prompt's words.
func askDescription(p *prompter, current string) (string, error) {
	question := "Describe this database for the agent (optional): "
	if current != "" {
		fmt.Fprintf(p.out, "Current description (press Enter to keep it):\n  %s\n", current)
		question = "New description: "
	}
	answer, err := p.line(question)
	if err != nil {
		return "", err
	}
	if answer == "" {
		return current, nil
	}
	return answer, nil
}

// describe changes only the description of an existing connection. Hosts read
// descriptions when they start querylynx, so a running session keeps the old one.
func describe(out io.Writer, configPath, name, description string) error {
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
		return fmt.Errorf("no connection %q in %s; to add it, run: querylynx connect %s", name, path, name)
	}
	conn.Description = strings.TrimSpace(description)
	cfg.Connections[name] = conn
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Updated the description of %q in %s; its connection string and password are unchanged.\n", name, path)
	fmt.Fprintln(out, "Agents see it in their next session.")
	return nil
}

// flagWasSet reports whether the command line set the flag, even to "".
func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

// savePassword stores the connection's password, bound to its connection
// string by config.BindPassword, in the store from names.
func savePassword(stores passwordStores, from, name, bound string) error {
	store, err := stores.open(from)
	if err != nil {
		return err
	}
	err = store.Set(name, bound)
	switch {
	case err == nil:
		return nil
	case from == config.PasswordFromKeychain:
		return fmt.Errorf("%w; nothing was saved. To keep the password in an owner-only file instead, run: querylynx connect --password-store file %s", err, name)
	default:
		return fmt.Errorf("%w; nothing was saved", err)
	}
}

// forgetPassword removes the connection's password from the store it used to
// read. A failure is reported, not returned: the new connection is saved.
func forgetPassword(out io.Writer, stores passwordStores, from, name string) {
	if err := deletePassword(stores.open, from, name); err != nil {
		fmt.Fprintf(out, "Could not remove its old password from %s: %v\n", storeName(from), err)
		return
	}
	fmt.Fprintf(out, "Removed its old password from %s.\n", storeName(from))
}

// deletePassword removes the connection's password from the store from names.
// A password that is already gone is not an error.
func deletePassword(open storeOpener, from, name string) error {
	store, err := open(from)
	if err != nil {
		return err
	}
	err = store.Delete(name)
	if errors.Is(err, secret.ErrNotFound) {
		return nil
	}
	return err
}

// storeName names the store a password_from value refers to, for messages.
func storeName(from string) string {
	switch from {
	case config.PasswordFromKeychain:
		return "the macOS keychain"
	case config.PasswordFromFile:
		path, err := config.SecretsPath()
		if err != nil {
			return "the QueryLynx password file"
		}
		return path
	default:
		return from
	}
}

// whoCanRead says who can read a password kept in the store from names.
func whoCanRead(from string) string {
	switch from {
	case config.PasswordFromKeychain:
		return "readable without a prompt only by this querylynx binary, which sends it only to the server it was saved for"
	case config.PasswordFromFile:
		return "readable only by your user account, though by any program it runs"
	default:
		return "outside the config file"
	}
}

const readOnlyRoleHint = `
QueryLynx runs every query read-only, but a role that cannot write is a second
guarantee. To create one, run as the database owner (choose your own password):

  CREATE ROLE querylynx_reader LOGIN PASSWORD '...';
  GRANT USAGE ON SCHEMA public TO querylynx_reader;
  GRANT SELECT ON ALL TABLES IN SCHEMA public TO querylynx_reader;

`

// runDisconnect removes a connection from the config file and its password
// from its password store. Host registrations stay: they serve every connection.
func runDisconnect(args []string) int {
	fs, configPath := newFlags("disconnect")
	if fs.Parse(args) != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: querylynx disconnect [--config PATH] NAME")
		return 2
	}
	if err := disconnect(os.Stdout, *configPath, fs.Arg(0), config.PasswordStore); err != nil {
		fmt.Fprintf(os.Stderr, "querylynx disconnect: %v\n", err)
		return 1
	}
	return 0
}

func disconnect(out io.Writer, configPath, name string, open storeOpener) error {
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
	if conn.PasswordFrom != "" {
		if err := deletePassword(open, conn.PasswordFrom, name); err != nil {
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
	if conn.PasswordFrom != "" {
		fmt.Fprintf(out, " and its password from %s", storeName(conn.PasswordFrom))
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
