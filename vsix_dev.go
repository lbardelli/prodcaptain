//go:build !release

package prodcaptain

// VSIX is the VS Code extension a release carries. A build without the
// release tag carries none: prodcaptain extension install refuses, and the
// extension is installed from the checkout's vscode/ instead.
var VSIX []byte
