package doctor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"

	"prodcaptain/internal/engine/stateio"
)

// DismissedFile is where Home keeps the newer-release warning the operator
// dismissed: its key, never its words.
func DismissedFile(home string) string { return filepath.Join(home, "state", "dismissed.json") }

// NoticeKey names a warning by its words: 16 hex digits of their sha256. The
// newer-release warning names both versions, so a newer release, or a check
// that fails, has another key.
func NoticeKey(summary string) string {
	sum := sha256.Sum256([]byte(summary))
	return hex.EncodeToString(sum[:8])
}

// noticeKey is what NoticeKey gives, and all `prodcaptain dismiss` takes.
var noticeKey = regexp.MustCompile(`^[0-9a-f]{16}$`)

// IsNoticeKey tells whether key is one NoticeKey could give.
func IsNoticeKey(key string) bool { return noticeKey.MatchString(key) }

// dismissedState is dismissed.json.
type dismissedState struct {
	NewerRelease string `json:"newer_release"`
}

// DismissNewerRelease keeps key as the dismissed newer-release warning, in
// place of any earlier one. Home stops showing that warning; doctor and every
// run start still give it (SEC-2).
func DismissNewerRelease(home, key string) error {
	if err := os.MkdirAll(filepath.Dir(DismissedFile(home)), 0o700); err != nil {
		return err
	}
	return stateio.WriteJSONAtomic(DismissedFile(home), dismissedState{NewerRelease: key})
}

// NewerReleaseDismissed tells whether the operator dismissed the warning
// whose key this is. A file that can't be read dismisses nothing.
func NewerReleaseDismissed(home, key string) bool {
	var s dismissedState
	data, err := os.ReadFile(DismissedFile(home)) // #nosec G304 -- ProdCaptain's own state file
	if err != nil || json.Unmarshal(data, &s) != nil {
		return false
	}
	return s.NewerRelease != "" && s.NewerRelease == key
}
