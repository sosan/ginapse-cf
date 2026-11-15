// Package store — embedded schema (drift-checked copy of migrations/001_init.sql).
//
// make schema-check diffs this file against ../migrations/001_init.sql so the
// wire contract can never drift silently.
package store

import _ "embed"

//go:embed 001_init.sql
var SchemaSQL string
