// Package prodcaptain holds the content the binary ships: the skills, the
// workflows, the handoff schemas and the release key's public half.
package prodcaptain

import (
	"embed"
	"io/fs"
)

//go:embed skills workflows schemas
var content embed.FS

// Content is the shipped content, rooted at the repository root: skills/<name>/,
// workflows/ and schemas/*.json. The architecture's Embedded content and
// native skills section says which are imported and which are ProdCaptain's own.
var Content fs.FS = content

// AllowedSigners is release/allowed_signers, the release key's public half:
// the only key prodcaptain update verifies a release against (ADR-010).
//
//go:embed release/allowed_signers
var AllowedSigners []byte
