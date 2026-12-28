package agentcli

// The agent CLI versions this release is tested with (ADR-015). Output
// fixtures recorded from them live in testdata/<provider>/<version>/.
const (
	PinnedClaudeVersion = "2.1.332"
	PinnedCodexVersion  = "0.177.4"
)

// Pin is the one tested build of an agent CLI (ADR-015): its version, and the
// vendor artifact prodcaptain install-cli downloads, with that artifact's sha256
// and the most bytes it may have. Recording a pin is a release-time step: the
// vendor checksum, the codesign team, then the fixtures.
type Pin struct {
	Provider string // claude or codex
	Version  string
	// Artifact is the vendor artifact: for Claude the release bucket's
	// darwin-arm64/claude, for Codex the release asset's name.
	Artifact string
	SHA256   string
	SizeCap  int64 // the artifact's most bytes
	// MultiAccount is whether this version is qualified for more than one
	// account (ADR-008, P31): it keeps each account's sign-in separate and
	// tells quota errors apart. It is set only when the provider passes its
	// spike conditions on this version; until then the provider has exactly
	// one account.
	MultiAccount bool
}

// Pins are the tested builds, by provider.
var Pins = map[string]Pin{
	"claude": {
		Provider: "claude", Version: PinnedClaudeVersion, Artifact: "darwin-arm64/claude",
		SHA256:  "5b8214f8f082f3187420b27b4063b9b4f4d9412cd66ea436d6d1966ad582700f",
		SizeCap: 383795280,
	},
	"codex": {
		Provider: "codex", Version: PinnedCodexVersion, Artifact: "codex-package-aarch64-apple-darwin.tar.gz",
		SHA256:  "3bde8796924a26ba7a424aca76c739634bad495517d605b712dbf0a1c565c32c",
		SizeCap: 170807262,
	},
}

// MinLimaVersion is the oldest Lima a project's runtime runs on (ADR-024):
// the only version its proof on a real Mac used. ProdCaptain never installs
// Lima; doctor and preflight offer brew install lima.
const MinLimaVersion = "2.3.2"

// DockerVersion is the Docker Engine a project's VM installs and runs
// (ADR-024): the version its proof on a real Mac used.
const DockerVersion = "29.10.2"

// The Ubuntu 26.04 image a project's VM is created from (ADR-024), as its proof
// on a real Mac used it: Lima checks the digest. It is named by itself, as
// Lima's ubuntu-lts template falls back to an image with no digest.
const (
	GuestImageURL    = "https://cloud-images.ubuntu.com/releases/resolute/release-20261212/ubuntu-26.04-server-cloudimg-arm64.img"
	GuestImageDigest = "sha256:7fd0f52ad740e2ab1b174b3019eded655ed9334a5815098eb0e8c0056b9ee950"
)

// Providers are the pinned CLIs, in the order install-cli installs them.
var Providers = []string{"claude", "codex"}

// MultiAccount reports whether provider's pinned CLI is qualified for more
// than one account (ADR-008). An unknown provider is not.
func MultiAccount(provider string) bool { return Pins[provider].MultiAccount }
