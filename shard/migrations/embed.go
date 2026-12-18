package migrations

import "embed"

// Files embeds the ordered SQL migration files shipped with the binary.
//
//go:embed *.sql
var Files embed.FS
