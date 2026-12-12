// Package migrations embeds the ordered SQL migration files.
package migrations

import "embed"

// FS holds the migration SQL files (0001_baseline.sql, ...).
//
//go:embed *.sql
var FS embed.FS
