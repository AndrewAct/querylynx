package secret

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"

	"querylynx/internal/privatefile"
)

// File returns a Store that keeps passwords in a JSON file at path, readable
// only by its owner. It serves systems without a keychain QueryLynx can use
// (Linux, Windows, containers) and users who choose it.
//
// It is weaker than the keychain, whose items only the querylynx binary that
// stored them can read without a prompt: any program running as the user can
// read this file, as with ~/.pgpass or ~/.aws/credentials. Like ssh with a
// private key, it refuses a file that other users can open.
func File(path string) Store { return passwordFile{path: path} }

type passwordFile struct {
	path string
}

// fileContents is the file's JSON form:
//
//	{"passwords": {"<connection name>": "<password>"}}
type fileContents struct {
	Passwords map[string]string `json:"passwords"`
}

func (f passwordFile) Get(connection string) (string, error) {
	passwords, err := f.read()
	if err != nil {
		return "", err
	}
	password, ok := passwords[connection]
	if !ok {
		return "", fmt.Errorf("%w in %s", ErrNotFound, f.path)
	}
	return password, nil
}

func (f passwordFile) Set(connection, password string) error {
	passwords, err := f.read()
	if err != nil {
		return err
	}
	passwords[connection] = password
	return f.write(passwords)
}

// Delete removes the connection's password, and the file once it holds none.
func (f passwordFile) Delete(connection string) error {
	passwords, err := f.read()
	if err != nil {
		return err
	}
	if _, ok := passwords[connection]; !ok {
		return fmt.Errorf("%w in %s", ErrNotFound, f.path)
	}
	delete(passwords, connection)
	if len(passwords) > 0 {
		return f.write(passwords)
	}
	if err := os.Remove(f.path); err != nil {
		return fmt.Errorf("remove the password file: %w", err)
	}
	return nil
}

// read returns the stored passwords by connection name; a missing file holds
// none. Its errors never quote the file, because the file holds passwords.
func (f passwordFile) read() (map[string]string, error) {
	file, err := os.Open(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the password file: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("check the password file: %w", err)
	}
	if err := checkOwnerOnly(f.path, info.Mode()); err != nil {
		return nil, err
	}

	var contents fileContents
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&contents); err != nil {
		// The decoder's message can quote the text around the error, which may
		// be part of a password, so it is not passed on.
		return nil, fmt.Errorf("the password file %s is not valid JSON of the form {\"passwords\": {...}}; fix it, or delete it and run `querylynx connect` again", f.path)
	}
	if contents.Passwords == nil {
		contents.Passwords = map[string]string{}
	}
	return contents.Passwords, nil
}

func (f passwordFile) write(passwords map[string]string) error {
	raw, err := json.MarshalIndent(fileContents{Passwords: passwords}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the password file: %w", err)
	}
	if err := privatefile.Write(f.path, append(raw, '\n')); err != nil {
		return fmt.Errorf("write the password file: %w", err)
	}
	return nil
}

// checkOwnerOnly refuses a password file that other users could read or
// change. Windows has no Unix permission bits; there the file relies on the
// access control of the user's profile folder.
func checkOwnerOnly(path string, mode fs.FileMode) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if mode.Perm()&0o077 != 0 {
		return fmt.Errorf("the password file %s is open to other users (mode %04o); restrict it with: chmod 600 %s", path, mode.Perm(), path)
	}
	return nil
}
