// Package secret keeps connection passwords in the operating system's credential
// store, so neither the QueryLynx config file nor a host agent's configuration
// holds them. Each password is stored under the connection's name.
package secret

import "errors"

// Service is the credential-store service name every QueryLynx password uses.
const Service = "querylynx"

// ErrNotFound means the store holds no password for the connection.
var ErrNotFound = errors.New("no password stored")

// ErrUnsupported means this platform has no credential store QueryLynx can use;
// use dsn_env or ~/.pgpass instead.
var ErrUnsupported = errors.New("no supported credential store on this platform")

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
