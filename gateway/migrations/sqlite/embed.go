package sqlite

import "embed"

// Files contains the forward-only SQLite Lite Mode migration lineage.
//
//go:embed *.sql
var Files embed.FS
