package app

import (
	"io"
	"os"

	"prodcaptain/internal/runs"
)

// watch runs `prodcaptain watch --json`, the extension's live updates (ADR-006):
// a JSON line, {"v":1,"type":…}, for each change to the runs or the
// settings, until stdin closes or the process that started it dies. It only
// reads, and writes no envelope after its lines unless it fails.
func (a *app) watch(args []string) (any, error) {
	for _, s := range args {
		if s != "--json" {
			return nil, errf(KindInvalidInput, "watch takes no arguments but --json")
		}
	}
	if !a.json {
		return nil, errf(KindInvalidInput, "watch writes JSON lines only: run prodcaptain watch --json")
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	var stdin io.Reader = os.Stdin
	if a.env.stdin != nil {
		stdin = a.env.stdin
	}
	a.streamed = true
	return nil, runs.Watch(runs.WatchOptions{Home: home, Version: Version, Out: a.out, Stdin: stdin})
}
