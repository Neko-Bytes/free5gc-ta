// Package redact hides a subscriber identifier (SUPI, GPSI, home DID) in an error text, so
// that it does not reach logs or answers: it can come back in the keys, URLs and DIDs that
// lower layers print. The error chain stays intact for errors.Is and errors.As.
package redact

import "strings"

// As returns err with every id in its text replaced by placeholder. A nil err or an
// empty id returns err unchanged.
func As(err error, id, placeholder string) error {
	if err == nil || id == "" {
		return err
	}
	return redacted{err: err, id: id, placeholder: placeholder}
}

type redacted struct {
	err         error
	id          string
	placeholder string
}

func (r redacted) Error() string { return strings.ReplaceAll(r.err.Error(), r.id, r.placeholder) }
func (r redacted) Unwrap() error { return r.err }
