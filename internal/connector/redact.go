package connector

import (
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Secrets must never appear in tool results, logs, or traces (safety Invariant 6).
// Connection errors are the risky path: a driver may echo the connection string,
// and pgx's own redaction covers only a URI's user-info password, not
// `?password=` in the query string.
//
// Redaction here works on password values rather than on the shape of the
// message: every password the DSN carries is found once, in each form it could
// be printed in, and removed from the text wherever it appears.

const redacted = "***"

// passwordParamRe matches a password as written in a key=value DSN or in a URI
// query string: quoted ('a b', with \' escapes) or bare up to a space or '&'.
var passwordParamRe = regexp.MustCompile(`(?i)\bpassword=('(?:[^'\\]|\\.)*'|[^\s&]*)`)

// RedactError returns an error whose message has every password in dsn
// removed. The original error is deliberately not wrapped: an Unwrap chain
// would let a caller print the unredacted message.
func RedactError(err error, dsn string) error {
	if err == nil {
		return nil
	}
	return errors.New(RedactSecrets(err.Error(), dsn))
}

// RedactSecrets replaces every password carried by dsn, as written, decoded,
// or re-encoded, with "***" in text. A very short password also masks
// unrelated text that happens to contain it; a garbled message is the
// acceptable cost of never leaking one.
func RedactSecrets(text, dsn string) string {
	for _, secret := range passwordForms(dsn) {
		text = strings.ReplaceAll(text, secret, redacted)
	}
	return text
}

// passwordForms lists the forms of each password in dsn that a message could
// contain, longest first so a longer form is replaced before its substrings.
func passwordForms(dsn string) []string {
	var written []string
	if pw, ok := userInfoPassword(dsn); ok {
		written = append(written, pw)
	}
	for _, m := range passwordParamRe.FindAllStringSubmatch(dsn, -1) {
		written = append(written, m[1])
	}

	forms := map[string]bool{}
	for _, w := range written {
		forms[w] = true
		for _, plain := range decodedPasswords(w) {
			forms[plain] = true
			forms[url.QueryEscape(plain)] = true
			forms[url.PathEscape(plain)] = true
			forms[userInfoEscape(plain)] = true
		}
	}
	delete(forms, "")

	out := make([]string, 0, len(forms))
	for f := range forms {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// userInfoPassword returns the password between "scheme://user:" and the last
// '@' of the authority, as written. It does not use url.Parse, so a string
// that fails to parse (a bad percent escape, for example) is still covered.
func userInfoPassword(dsn string) (string, bool) {
	_, rest, ok := strings.Cut(dsn, "://")
	if !ok {
		return "", false
	}
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return "", false
	}
	_, password, hasPassword := strings.Cut(authority[:at], ":")
	return password, hasPassword
}

// decodedPasswords returns the plain values a written password may stand for:
// without key=value quotes and escapes, and percent-decoded.
func decodedPasswords(written string) []string {
	plain := []string{written}
	if len(written) >= 2 && strings.HasPrefix(written, "'") && strings.HasSuffix(written, "'") {
		unquoted := written[1 : len(written)-1]
		unquoted = strings.ReplaceAll(unquoted, `\'`, `'`)
		unquoted = strings.ReplaceAll(unquoted, `\\`, `\`)
		plain = append(plain, unquoted)
	}
	if decoded, err := url.PathUnescape(written); err == nil {
		plain = append(plain, decoded)
	}
	if decoded, err := url.QueryUnescape(written); err == nil {
		plain = append(plain, decoded)
	}
	return plain
}

// userInfoEscape returns password as url.URL prints it in user info.
func userInfoEscape(password string) string {
	_, escaped, _ := strings.Cut(url.UserPassword("u", password).String(), ":")
	return escaped
}
