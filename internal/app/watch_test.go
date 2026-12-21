package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/runs"
)

// watchFixture is where the recorded output of `prodcaptain watch --json` is
// kept, for the webview's tests to read: each line is one line watch wrote.
const watchFixture = "../../testdata/watch/watch.jsonl"

// watchFlow is a run that fails at its gate until the gate file exists.
const watchFlow = `name: flow
params:
  - name: gate
steps:
  - id: gate
    command: "test -f {{gate}}"
  - id: done
    command: "echo done"
`

// watchLineDoc is a line of watch as the extension reads it.
type watchLineDoc struct {
	V     int             `json:"v"`
	Type  string          `json:"type"`
	RunID string          `json:"run_id"`
	Event json.RawMessage `json:"event"`
}

// What changes from one recording to the next in a run's events.
var (
	timestamps = regexp.MustCompile(`"ts":"[^"]*"`)
	durations  = regexp.MustCompile(`"(duration_ms|active_duration_ms)":[0-9]+`)
	sessions   = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

// TestWatchFixtures records what `prodcaptain watch --json` writes while the
// settings change and a run fails at its gate, is resumed and completes, and
// checks that the recorded file is what watch writes now. Run with -update
// to record it again.
//
// When a look at the run folders falls against a run's events depends on
// timing, so the recording is kept by phase: each phase's runs_changed lines
// are one, first, then its events in the order the run wrote them, then its
// config_changed.
func TestWatchFixtures(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	gate := filepath.Join(t.TempDir(), "gate")
	writeFiles(t, home, map[string]string{"oldfactory.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	bfHome := filepath.Join(home, "prodcaptain")
	vars := map[string]string{"PRODCAPTAIN_HOME": bfHome}
	doctortest.CurrentReleases(t, bfHome)
	content := fstest.MapFS{
		"workflows/flow-v1.0.yaml": {Data: []byte(watchFlow)},
		"schemas/sample.json":      {Data: []byte("{}\n")},
	}
	environment := func(dir string, stdin io.Reader) env {
		return env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: dir, content: content, stdin: stdin}
	}
	call := func(dir string, args ...string) runDoc {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(append(args, "--json"), &stdout, &stderr, environment(dir, nil))
		var d runDoc
		if err := json.Unmarshal(stdout.Bytes(), &d); err != nil || code != 0 {
			t.Fatalf("%v = %d: %q (%v)\nstderr: %s", args, code, stdout.String(), err, stderr.String())
		}
		return d
	}
	call(home, "profile", "import", "oldfactory.json")

	stdin, closeStdin := io.Pipe()
	out, written := io.Pipe()
	ended := make(chan int, 1)
	var stderr bytes.Buffer
	go func() {
		ended <- run([]string{"watch", "--json"}, written, &stderr, environment(home, stdin))
		_ = written.Close()
	}()
	t.Cleanup(func() { _ = closeStdin.Close() })
	lines := make(chan watchLineDoc, 1000)
	raw := make(chan string, 1000)
	go func() {
		s := bufio.NewScanner(out)
		s.Buffer(nil, 1<<20)
		for s.Scan() {
			var l watchLineDoc
			if err := json.Unmarshal(s.Bytes(), &l); err != nil {
				l.Type = "not JSON"
			}
			raw <- s.Text()
			lines <- l
		}
		close(lines)
	}()

	// phase collects what watch writes until done says the phase has ended.
	var phases [][]string
	phase := func(done func(seen []watchLineDoc) bool) {
		t.Helper()
		var seen []watchLineDoc
		var text []string
		deadline := time.After(20 * time.Second)
		for !done(seen) {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("watch ended (%s); got %v", stderr.String(), text)
				}
				seen, text = append(seen, l), append(text, <-raw)
			case <-deadline:
				t.Fatalf("the phase did not end in 20s; watch wrote %v", text)
			}
		}
		phases = append(phases, text)
	}
	has := func(seen []watchLineDoc, kind, event string) bool {
		for _, l := range seen {
			if l.Type == kind && (event == "" || strings.Contains(string(l.Event), `"type":"`+event+`"`)) {
				return true
			}
		}
		return false
	}
	// Watch reports only what changes once it has first looked, which this
	// test can't see: the settings are changed until watch reports it.
	efforts := []string{"high", "low"}
	deadline := time.After(20 * time.Second)
	for i := 0; len(phases) == 0; i++ {
		call(home, "config", "set", "roles.implementer.effort", efforts[i%2])
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("watch ended before it reported a settings change: %s", stderr.String())
			}
			if l.Type != runs.WatchConfigChanged {
				t.Fatalf("watch wrote %s; want config_changed", <-raw)
			}
			phases = append(phases, []string{<-raw})
		case <-time.After(3 * time.Second):
		case <-deadline:
			t.Fatal("watch reported none of the settings changes made in 20s")
		}
	}

	d := call(repo, "run", "flow", "gate="+gate, "--foreground")
	if d.Result.Status != "failed" {
		t.Fatalf("the run is %q, want failed at its gate", d.Result.Status)
	}
	id := d.RunID
	phase(func(seen []watchLineDoc) bool {
		return has(seen, runs.WatchRunsChanged, "") && has(seen, runs.WatchRunEvent, "run_end")
	})
	writeFiles(t, filepath.Dir(gate), map[string]string{"gate": ""})
	if d := call(home, "resume", id, "--foreground"); d.Result.Status != "completed" {
		t.Fatalf("the resumed run is %q, want completed", d.Result.Status)
	}
	phase(func(seen []watchLineDoc) bool {
		return has(seen, runs.WatchRunsChanged, "") && has(seen, runs.WatchRunEvent, "run_end")
	})

	if err := closeStdin.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-ended:
		if code != 0 {
			t.Fatalf("watch ended with %d: %s", code, stderr.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("watch did not end in 20s after its stdin closed")
	}

	paths := map[string]string{home: "/fixture/home", repo: "/fixture/sample", filepath.Dir(gate): "/fixture/files"}
	got := normalizeWatch(t, phases, id, paths)
	if *update {
		if err := os.MkdirAll(filepath.Dir(watchFixture), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(watchFixture, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(watchFixture)
	if err != nil || !bytes.Equal(want, got) {
		t.Errorf("%s is not what watch writes now (%v); run go test ./internal/app -run TestWatchFixtures -update and review the diff\n%s", watchFixture, err, got)
	}
}

// normalizeWatch is the recording of the phases: in each, one runs_changed
// first if there was any, the run events in order, then the config changes.
// The run phases change no setting, so a config_changed in one comes late
// from the settings setup, the first phase: it is checked, and left out;
// with the run's ID, its sessions, its folders, its times and its durations
// as placeholders. Every line is checked to be a watch line first.
func normalizeWatch(t *testing.T, phases [][]string, id string, paths map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	ids := map[string]string{id: "20260101-000000-000001"}
	for i, phase := range phases {
		var changed, events, config []string
		for _, line := range phase {
			var l watchLineDoc
			if err := json.Unmarshal([]byte(line), &l); err != nil || l.V != Version {
				t.Fatalf("watch wrote %q, not a watch line (%v)", line, err)
			}
			switch {
			case l.Type == runs.WatchRunsChanged && l.RunID == "" && l.Event == nil:
				changed = []string{line}
			case l.Type == runs.WatchRunEvent && l.RunID == id && json.Valid(l.Event):
				events = append(events, line)
			case l.Type == runs.WatchConfigChanged && l.RunID == "" && l.Event == nil:
				if i == 0 {
					config = append(config, line)
				}
			default:
				t.Fatalf("watch wrote %q, not one of its lines", line)
			}
		}
		for _, line := range append(append(changed, events...), config...) {
			for _, real := range []string{id} {
				line = strings.ReplaceAll(line, real, ids[real])
			}
			for dir, placeholder := range paths {
				for _, d := range []string{dir, resolved(dir)} {
					line = strings.ReplaceAll(line, d, placeholder)
				}
			}
			line = timestamps.ReplaceAllString(line, `"ts":"2026-01-01T00:00:00Z"`)
			line = durations.ReplaceAllString(line, `"$1":0`)
			line = sessions.ReplaceAllStringFunc(line, func(s string) string {
				if _, ok := ids[s]; !ok {
					ids[s] = fmt.Sprintf("00000000-0000-0000-0000-%012d", len(ids))
				}
				return ids[s]
			})
			b.WriteString(line + "\n")
		}
	}
	return b.Bytes()
}

// resolved is dir with its symbolic links resolved, as a run records it.
func resolved(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return dir
}

// watch takes only --json, and writes only JSON.
func TestWatchRefusesArguments(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"HOME": t.TempDir()}
	if code, stdout, stderr := invoke(t, "darwin", "arm64", vars, "", "watch"); code == 0 || stdout != "" || !strings.Contains(stderr, "prodcaptain watch --json") {
		t.Errorf("watch without --json = %d, %q, %q; want it refused", code, stdout, stderr)
	}
	for _, args := range [][]string{{"watch", "--json", "now"}, {"watch", "--follow", "--json"}} {
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", args...)
		if d := decode(t, stdout); code == 0 || d.Error == nil || d.Error.Kind != KindInvalidInput {
			t.Errorf("%v = %d, %s; want it refused as invalid input", args, code, stdout)
		}
	}
}
