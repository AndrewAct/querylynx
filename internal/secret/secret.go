// Package secret keeps connection passwords apart from the QueryLynx config
// file and from every host agent's configuration: in the operating system's
// keychain, or in an owner-only password file where there is none. Each
// password is stored under the connection's name.
package secret

import "errors"

// Service is the credential-store service name every QueryLynx password uses.
const Service = "querylynx"

// ErrNotFound means the store holds no password for the connection.
var ErrNotFound = errors.New("no password stored")

// ErrUnsupported means this platform has no keychain QueryLynx can use; keep
// the password in the password file (File) instead.
var ErrUnsupported = errors.New("no keychain QueryLynx can use on this system")

// Store reads and writes connection passwords by connection name.
type Store interface {
	Get(connection string) (string, error)
	Set(connection, password string) error
	Delete(connection string) error
}

// Memory is an in-process Store for tests and for checking a connection before
// its password is saved.
type Memory map[string]string

func (m Memory) Get(connection string) (string, error) {
	password, ok := m[connection]
	if !ok {
		return "", ErrNotFound
	}
	return password, nil
}

func (m Memory) Set(connection, password string) error {
	m[connection] = password
	return nil
}

func (m Memory) Delete(connection string) error {
	delete(m, connection)
	return nil
}
