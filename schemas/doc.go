// Package schemas exposes the Smith JSON Schema contracts embedded in the
// binary. The schema files in this directory are the canonical copies; they
// are validated against at document load time and published on the docs
// site under schemas/ (kept byte-identical by sync_test.go).
package schemas

import "embed"

// FS holds the five Smith document schemas.
//
//go:embed *.schema.json
var FS embed.FS
