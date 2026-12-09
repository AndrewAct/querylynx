//go:build !(darwin && cgo)

package secret

// KeychainSupported reports whether this build can keep passwords in the OS
// keychain. Only the macOS keychain is supported so far; elsewhere passwords go
// to the password file (File).
const KeychainSupported = false

// Keychain returns a Store that reports ErrUnsupported.
func Keychain() Store { return unsupported{} }

type unsupported struct{}

func (unsupported) Get(string) (string, error) { return "", ErrUnsupported }
func (unsupported) Set(string, string) error   { return ErrUnsupported }
func (unsupported) Delete(string) error        { return ErrUnsupported }
