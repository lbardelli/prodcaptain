package doctor

import (
	"os"
	"path/filepath"
	"testing"
)

// A dismissed key hides only the warning with those words; a later dismissal
// replaces it, and a file that can't be read dismisses nothing.
func TestNewerReleaseDismissed(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	a, b := NoticeKey("claude 2.2.0 (pinned 2.1.332)"), NoticeKey("claude 2.3.0 (pinned 2.1.332)")
	if a == b || !IsNoticeKey(a) || IsNoticeKey("claude") || IsNoticeKey(a+"0") {
		t.Fatalf("keys %q and %q", a, b)
	}
	if NewerReleaseDismissed(home, a) {
		t.Error("nothing dismissed yet, but a is")
	}
	if err := DismissNewerRelease(home, a); err != nil {
		t.Fatal(err)
	}
	if !NewerReleaseDismissed(home, a) || NewerReleaseDismissed(home, b) {
		t.Error("after dismissing a: want a dismissed, b not")
	}
	if err := DismissNewerRelease(home, b); err != nil {
		t.Fatal(err)
	}
	if NewerReleaseDismissed(home, a) || !NewerReleaseDismissed(home, b) {
		t.Error("after dismissing b: want only b dismissed")
	}
	if err := os.WriteFile(DismissedFile(home), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if NewerReleaseDismissed(home, b) || filepath.Base(DismissedFile(home)) != "dismissed.json" {
		t.Error("an unreadable file dismissed b")
	}
}
