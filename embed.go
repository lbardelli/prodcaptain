// Package prodcaptain holds the content the binary ships: the skills, the
// workflows and the handoff schemas.
package prodcaptain

import (
	"embed"
	"io/fs"
)

//go:embed skills workflows schemas
var content embed.FS

// Content is the shipped content, rooted at the repository root: skills/<name>/,
// workflows/ and schemas/*.json. docs/imports.md records where each imported
// file came from.
var Content fs.FS = content
