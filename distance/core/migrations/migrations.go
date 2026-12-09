// Package migrations embeds the Distance Core forward-only SQL migration
// set (A-12; D-P3-01). The db package runs this set via migrate/v4; Core
// owns the SQL, db owns the runner. No Go logic lives here.
package migrations

import "embed"

//go:embed *.up.sql
var FS embed.FS
