//go:build darwin && cgo

package secret

import (
	"fmt"

	"github.com/keybase/go-keychain"
)

// KeychainSupported reports whether this build can keep passwords in the OS
// keychain: true for macOS builds with cgo.
const KeychainSupported = true

// Keychain returns the macOS login keychain. Items are written through the
// native Security framework, so the keychain trusts only the querylynx binary
// that stored them: another program, including the `security` command, gets a
// system prompt before it can read a password. A rebuilt binary counts as
// another program, so its first read prompts once ("Always Allow").
func Keychain() Store { return macKeychain{} }

type macKeychain struct{}

func (macKeychain) Get(connection string) (string, error) {
	password, err := keychain.GetGenericPassword(Service, connection, "", "")
	if err != nil {
		return "", fmt.Errorf("read the keychain: %w", err)
	}
	if password == nil {
		return "", fmt.Errorf("%w in the keychain", ErrNotFound)
	}
	return string(password), nil
}

func (macKeychain) Set(connection, password string) error {
	item := keychain.NewGenericPassword(Service, connection, "QueryLynx: "+connection, []byte(password), "")
	item.SetDescription("QueryLynx database password")
	item.SetSynchronizable(keychain.SynchronizableNo)
	// Replace any earlier password for this connection.
	if err := keychain.DeleteGenericPasswordItem(Service, connection); err != nil && err != keychain.ErrorItemNotFound {
		return fmt.Errorf("replace the keychain item: %w", err)
	}
	if err := keychain.AddItem(item); err != nil {
		return fmt.Errorf("write the keychain: %w", err)
	}
	return nil
}

func (macKeychain) Delete(connection string) error {
	err := keychain.DeleteGenericPasswordItem(Service, connection)
	if err == keychain.ErrorItemNotFound {
		return fmt.Errorf("%w in the keychain", ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("delete from the keychain: %w", err)
	}
	return nil
}
