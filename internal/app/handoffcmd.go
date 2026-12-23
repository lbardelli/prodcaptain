package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"prodcaptain/internal/factory/handoff"
)

// KindHandoffInvalid is a handoff that `prodcaptain handoff validate` checked
// and found invalid.
const KindHandoffInvalid = "handoff_invalid"

// handoffValidated is what `prodcaptain handoff validate` reports of a valid
// handoff.
type handoffValidated struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Valid  bool   `json:"valid"`
}

// handoffCommand runs `prodcaptain handoff validate <path> [--run <run>]`, which
// an agent runs on the handoff it wrote before it ends (#175). It checks the
// file against the handoff schema of the run's snapshot, or with no --run the
// schema this build ships, exactly as the run's handoff.validate does, and
// changes nothing. An invalid handoff fails the command, with what is wrong.
func (a *app) handoffCommand(argv []string) (any, error) {
	usage := errf(KindInvalidInput, "usage: prodcaptain handoff validate <path> [--run <run>] [--json]")
	rest := withoutJSON(argv)
	if len(rest) < 2 || rest[0] != "validate" {
		return nil, usage
	}
	var file, run string
	for i := 1; i < len(rest); i++ {
		switch s := rest[i]; {
		case s == "--run" && i+1 < len(rest) && run == "":
			i++
			run = rest[i]
		case strings.HasPrefix(s, "--run=") && len(s) > len("--run=") && run == "":
			run = strings.TrimPrefix(s, "--run=")
		case file == "" && s != "" && s[0] != '-':
			file = s
		default:
			return nil, usage
		}
	}
	if file == "" {
		return nil, usage
	}
	schemas := a.env.content
	if run != "" {
		dir, err := a.runDir(run)
		if err != nil {
			return nil, err
		}
		if schemas, err = handoff.Content(dir); err != nil {
			return nil, err
		}
	}
	path, err := a.resolve(file)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the file the caller names, read only
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &Error{Kind: KindHandoffInvalid, Message: "there is no handoff at " + file + ": write it there, per the handoff schema"}
	}
	if err != nil {
		return nil, err
	}
	h, fault, err := handoff.Check(schemas, data)
	if err != nil {
		return nil, err
	}
	if fault != nil {
		return nil, &Error{Kind: KindHandoffInvalid, Message: fmt.Sprintf("the handoff at %s is invalid: %v", file, fault),
			Next: "fix each fault in " + file + ", then run this check again"}
	}
	a.text("the handoff at %s is valid (status %s)", file, h.Status)
	return handoffValidated{Path: file, Status: h.Status, Valid: true}, nil
}
