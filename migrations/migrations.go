// Package migrations embeds the SQL migration files into the Go binary,
// so the app can create/upgrade its tables on startup without extra files.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
