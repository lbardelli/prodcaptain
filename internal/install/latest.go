package install

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"prodcaptain/internal/ghx"
)

// CodexHost is the GitHub host of CodexRepo, the public vendor repository
// Codex's newest release is read from.
const CodexHost = "github.com"

// latestCap is the most bytes of the Claude bucket's latest object, a plain
// version string.
const latestCap = 1 << 10

// releaseVersion is a published release's version: X.Y.Z, and nothing else.
var releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// Latest is the newest published version of provider's CLI (SEC-2). For
// Claude Code it is the release bucket's latest object, a plain version
// string; for Codex, gh's latest openai/codex release, the newest that isn't a
// prerelease, tagged rust-v<version>. An answer that is not an X.Y.Z version
// is an error, as is any failed request.
func (in *Installer) Latest(ctx context.Context, provider string) (string, error) {
	switch provider {
	case "claude":
		return in.latestClaude(ctx)
	case "codex":
		return in.latestCodex(ctx)
	default:
		return "", fmt.Errorf("no release source for %q", provider)
	}
}

func (in *Installer) latestClaude(ctx context.Context) (string, error) {
	base, host, err := in.claudeBase()
	if err != nil {
		return "", err
	}
	source := base + "/latest"
	data, err := fetch(ctx, in.httpClient(host), source, latestCap)
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(data))
	if !releaseVersion.MatchString(version) {
		return "", fmt.Errorf("%s gave %s, not an X.Y.Z version", source, quoteShort(version))
	}
	return version, nil
}

func (in *Installer) latestCodex(ctx context.Context) (string, error) {
	gh := in.GH
	if gh == nil {
		gh = &ghx.Client{}
	}
	// The public vendor repository, whatever host GH_HOST or gh's sign-ins
	// would choose.
	out, err := gh.Read(ctx, "api", "repos/"+CodexRepo+"/releases/latest", "--hostname", CodexHost, "--jq", ".tag_name")
	if err != nil {
		return "", fmt.Errorf("gh api repos/%s/releases/latest --hostname %s: %w", CodexRepo, CodexHost, err)
	}
	tag := strings.TrimSpace(string(out))
	version, ok := strings.CutPrefix(tag, "rust-v")
	if !ok || !releaseVersion.MatchString(version) {
		return "", fmt.Errorf("the latest %s release is tagged %s, not rust-v<X.Y.Z>", CodexRepo, quoteShort(tag))
	}
	return version, nil
}

// claudeBase is Claude Code's release bucket, without a trailing slash, and
// its host. It must be an https URL.
func (in *Installer) claudeBase() (base, host string, err error) {
	base = in.ClaudeBase
	if base == "" {
		base = ClaudeReleases
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", "", fmt.Errorf("Claude Code's release bucket %q is not an https URL", base)
	}
	return strings.TrimSuffix(base, "/"), u.Host, nil
}

// quoteShort quotes s for an error, cut to 64 bytes, so an unexpected body
// can't flood the message.
func quoteShort(s string) string {
	const most = 64
	if len(s) > most {
		return fmt.Sprintf("%q…", s[:most])
	}
	return fmt.Sprintf("%q", s)
}
