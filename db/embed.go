// Package db embeds the migration files so a built binary is self-contained.
package db

import "embed"

// FS contains the Goose SQL migrations. It is embedded to keep offline/CI
// builds reproducible and to avoid runtime filesystem lookups.
//
//go:embed migrations/*.sql
var FS embed.FS
