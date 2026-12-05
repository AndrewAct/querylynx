//go:build !(darwin && cgo)

package secret

// Keychain returns a Store that reports ErrUnsupported: only the macOS keychain
// is supported so far. Use dsn_env or ~/.pgpass on other platforms.
func Keychain() Store { return unsupported{} }

type unsupported struct{}

func (unsupported) Get(string) (string, error) { return "", ErrUnsupported }
func (unsupported) Set(string, string) error   { return ErrUnsupported }
func (unsupported) Delete(string) error        { return ErrUnsupported }
