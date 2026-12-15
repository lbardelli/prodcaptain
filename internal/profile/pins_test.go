package profile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"prodcaptain/internal/engine/config"
)

// P4: a run's pins are written once, before its first step, and a later change
// only grows changes[]: the pins the run started with keep their values.
func TestPinsImmutable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	resolved, err := Resolve(Layer{}, Layer{Roles: map[string]Role{"implementer": {Model: "m1", Effort: "high"}}}, Layer{})
	if err != nil {
		t.Fatal(err)
	}
	doc := []byte(`{"id": "sample"}`)
	pins := NewPins(resolved, doc)
	if sum := sha256.Sum256(doc); pins.ProfileSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("profile sha256 = %q, want the profile document's", pins.ProfileSHA256)
	}
	if got := pins.Roles["implementer"]; got != (config.RolePin{Provider: "claude", Model: "m1", Effort: "high"}) {
		t.Fatalf("implementer pin = %+v", got)
	}
	if err := WritePins(dir, pins); err != nil {
		t.Fatal(err)
	}
	first, err := ReadPins(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Written once: a second write is refused and changes nothing.
	again := pins
	again.Budgets = map[string]int{"research": 1}
	if err := WritePins(dir, again); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second WritePins = %v, want it refused as existing", err)
	}

	// Changes are appended, in order, each with the value it replaced.
	if err := AppendPinChange(dir, PinChange{Key: "roles.implementer.model", To: "m2", Reason: "resume --model"}); err != nil {
		t.Fatal(err)
	}
	if err := AppendPinChange(dir, PinChange{Key: "roles.implementer.model", To: "m3"}); err != nil {
		t.Fatal(err)
	}
	if err := AppendPinChange(dir, PinChange{Key: "budgets.research", To: "4"}); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []PinChange{
		{Key: "roles.implementer.provider", To: "other"}, // no CLI could run it
		{Key: "roles.nobody.model", To: "m"},
		{Key: "budgets.research", To: "6"}, // above its ceiling
		{Key: "profile_sha256", To: "x"},
	} {
		if err := AppendPinChange(dir, refused); err == nil {
			t.Errorf("AppendPinChange(%+v) = nil, want it refused", refused)
		}
	}
	after, err := ReadPins(dir)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(first.Roles, after.Roles); diff != "" {
		t.Errorf("the pinned roles changed (-first +after):\n%s", diff)
	}
	if diff := cmp.Diff(first.Budgets, after.Budgets); diff != "" || after.ProfileSHA256 != first.ProfileSHA256 {
		t.Errorf("the pinned budgets or profile changed (-first +after):\n%s", diff)
	}
	var steps []string
	for _, c := range after.Changes {
		steps = append(steps, c.Key+":"+c.From+"->"+c.To)
		if c.At.IsZero() {
			t.Errorf("change %s has no time", c.Key)
		}
	}
	if want := []string{"roles.implementer.model:m1->m2", "roles.implementer.model:m2->m3", "budgets.research:3->4"}; !cmp.Equal(steps, want) {
		t.Errorf("changes = %v, want %v", steps, want)
	}

	// What the run uses has every change applied.
	effective := after.Effective()
	if effective.Roles["implementer"].Model != "m3" || effective.Budgets["research"] != 4 {
		t.Errorf("effective pins = %+v, want model m3 and research 4", effective)
	}

	// The file still holds the first pins verbatim, above the changes.
	data, err := os.ReadFile(filepath.Join(dir, PinsFile))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	roles, _ := json.Marshal(first.Roles)
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw["roles"]); err != nil || compact.String() != string(roles) {
		t.Errorf("pins.json roles = %s, want %s", compact.String(), roles)
	}
	if !strings.Contains(string(data), `"reason": "resume --model"`) {
		t.Errorf("pins.json lost a change's reason:\n%s", data)
	}
}
