// Package dberr classifies SQLite errors so handlers can return 4xx only for
// genuine client errors and let everything else surface as a masked 5xx.
package dberr

import (
	"database/sql"
	"errors"
	"strings"

	"modernc.org/sqlite"
)

// IsNotFound reports a missing row.
func IsNotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// IsUnique reports a UNIQUE / PRIMARY KEY constraint violation.
func IsUnique(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		code := se.Code()
		// SQLITE_CONSTRAINT, _UNIQUE and _PRIMARYKEY.
		if code == 19 || code == 2067 || code == 1555 {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "unique constraint failed")
}
