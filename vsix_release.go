//go:build release

package prodcaptain

import _ "embed"

// VSIX is the VS Code extension a release carries, which tools/release
// packages into vscode/dist/ before it builds the binary with the release
// tag. One signature then covers the binary and the extension
// (architecture, Release, signing and acceptance: VSIX).
//
//go:embed vscode/dist/prodcaptain.vsix
var VSIX []byte
