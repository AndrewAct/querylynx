// Package privatefile writes files that only their owner can read: the
// QueryLynx config file and the password file.
package privatefile

import (
	"os"
	"path/filepath"
)

// Write replaces the file at path with data, readable and writable only by
// its owner, and creates missing directories as owner-only.
//
// The data goes to a temporary file in the same directory, is flushed to disk,
// and is then renamed over path. A reader, or the file after a crash, holds
// the old contents or the new, never half of either.
func Write(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp already creates the file as 0600; set it explicitly so the
	// guarantee does not rest on a library default.
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
