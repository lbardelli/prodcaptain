package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"prodcaptain/internal/doctor/doctortest"
)

// A long value's file is read only when it is a regular, non-empty UTF-8
// text file of at most MaxTextFile bytes; anything else is refused with what
// to do instead, and the text of a good one comes back unchanged (#189).
func TestReadTextFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	overview := "# Export\n\nLet operators export a run's summary.\n\n## Scope\n- Markdown\n- JSON\n\r\nLast line"
	writeFiles(t, dir, map[string]string{
		"overview.md": "\xef\xbb\xbf" + overview,
		"empty.md":    "",
		"blank.txt":   " \n\t\n",
		"brief.pdf":   "%PDF-1.7\n\x00\x01binary",
		"latin1.txt":  "caf\xe9\n",
		"large.md":    strings.Repeat("a", MaxTextFile+1),
		"limit.md":    strings.Repeat("a", MaxTextFile),
	})
	if err := os.Mkdir(filepath.Join(dir, "folder.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(dir, "locked.md")
	writeFiles(t, dir, map[string]string{"locked.md": "secret\n"})
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}

	got, err := readTextFile(filepath.Join(dir, "overview.md"))
	if err != nil || got.Name != "overview.md" || got.Text != overview {
		t.Errorf("overview.md = %+v, %v; want its name and its text unchanged, without the byte order mark", got, err)
	}
	if got, err := readTextFile(filepath.Join(dir, "limit.md")); err != nil || len(got.Text) != MaxTextFile {
		t.Errorf("a file of exactly %d bytes = %d bytes, %v; want it read", MaxTextFile, len(got.Text), err)
	}
	for file, why := range map[string]string{
		"empty.md":   "the file empty.md is empty",
		"blank.txt":  "the file blank.txt is empty",
		"brief.pdf":  "the file brief.pdf is not text",
		"latin1.txt": "the file latin1.txt is not text",
		"large.md":   "the file large.md is larger than 128 KiB",
		"folder.md":  "the file folder.md is not a file",
		"missing.md": "the file missing.md does not exist",
	} {
		_, err := readTextFile(filepath.Join(dir, file))
		var e *Error
		if !asError(err, &e) || e.Kind != KindInvalidInput || !strings.HasPrefix(e.Message, why) || !strings.Contains(e.Next, "Markdown or plain text") {
			t.Errorf("%s: %v; want %q with what to choose instead", file, err, why)
		}
		if e != nil && strings.Contains(e.Message, dir) {
			t.Errorf("%s: %q names the file's folder; want its name only", file, e.Message)
		}
	}
	if os.Geteuid() != 0 {
		if _, err := readTextFile(unreadable); err == nil || !strings.Contains(err.Error(), "the file locked.md can't be read") {
			t.Errorf("an unreadable file: %v; want it refused", err)
		}
		// A folder that can't be searched fails the file's stat: the
		// message names the file, never its folder.
		closed := filepath.Join(dir, "closed")
		writeFiles(t, closed, map[string]string{"inside.md": "text\n"})
		if err := os.Chmod(closed, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
		_, err := readTextFile(filepath.Join(closed, "inside.md"))
		if err == nil || !strings.Contains(err.Error(), "the file inside.md can't be read: permission denied") || strings.Contains(err.Error(), dir) {
			t.Errorf("a file whose folder can't be searched: %v; want it refused by name only", err)
		}
	}

	// A named pipe is refused at once: opening it would wait for a writer.
	pipe := filepath.Join(dir, "pipe.md")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readTextFile(pipe)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "the file pipe.md is not a file") {
			t.Errorf("a named pipe: %v; want it refused as not a file", err)
		}
	case <-time.After(10 * time.Second):
		t.Errorf("a named pipe: still waiting after 10s; want it refused without being opened")
		// Let the blocked open return, so the test can end.
		if w, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
	}
}

// asError is errors.As for the app's *Error.
func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}

// prodcaptain text-file answers with a file's name and text, from a folder
// outside the project too, and refuses a file it can't use (#189).
func TestTextFileCommand(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"overview.md": "# Goal\n\n- one\n- two\n", "-dash.md": "dash\n"})
	call := func(args ...string) (int, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"text-file", "--json"}, args...), &stdout, &stderr, env{
			goos: "darwin", goarch: "arm64", getenv: func(string) string { return "" }, dir: t.TempDir(),
		})
		return code, stdout.String()
	}
	code, out := call("--", filepath.Join(outside, "overview.md"))
	var doc struct {
		Result textFile `json:"result"`
		Error  *Error   `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 || doc.Error != nil || doc.Result != (textFile{Name: "overview.md", Text: "# Goal\n\n- one\n- two\n"}) {
		t.Errorf("text-file = %d, %s; want the file's name and text", code, out)
	}
	if code, out := call("--", filepath.Join(outside, "-dash.md")); code != 0 || !strings.Contains(out, `"name":"-dash.md"`) {
		t.Errorf("a path after -- that looks like a flag = %d, %s; want it read", code, out)
	}
	if code, out := call("--", filepath.Join(outside, "nothing.md")); code == 0 || !strings.Contains(out, `"kind":"invalid_input"`) || !strings.Contains(out, "nothing.md does not exist") {
		t.Errorf("a missing file = %d, %s; want it refused", code, out)
	}
	if code, out := call(); code == 0 || !strings.Contains(out, "text-file takes one path") {
		t.Errorf("no path = %d, %s; want the usage", code, out)
	}
}

// prodcaptain run reads a long value's <name>-file=<path> into the value: the
// run keeps the text, line breaks included, and the file's name, so a later
// change to the file changes neither the run nor its rerun. Feature intake
// takes one of goal, goal-file and issue, and a refusal names those given
// (#189).
func TestRunGoalFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := gitRepo(t, map[string]string{"a.txt": "a\n"})
	outside := t.TempDir()
	overview := "# Export\n\nLet operators export a run's summary.\n\n## Scope\n- Markdown\n- JSON\n"
	writeFiles(t, outside, map[string]string{"overview.md": overview, "empty.md": ""})
	out := filepath.Join(t.TempDir(), "goal")
	writeFiles(t, home, map[string]string{"oldfactory.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "inception",
		"context": {"docs": []}, "agent_runner_profile": "default",
		"checks": [{"id": "deps", "command": "make deps", "required": true, "timeout_s": 60}]}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain")}
	doctortest.CurrentReleases(t, vars["PRODCAPTAIN_HOME"])
	content := fstest.MapFS{
		"workflows/feature-intake-v1.0.yaml": {Data: []byte(`name: feature-intake
params:
  - name: goal
    required: false
    default: ""
    long: true
  - name: issue
    required: false
    default: ""
  - name: out
steps:
  - id: write
    command: "printf %s {{goal}} > {{out}}"
`)},
		"schemas/sample.json": {Data: []byte("{}\n")},
	}
	call := func(dir string, args ...string) (int, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run(append(args, "--json"), &stdout, &stderr, env{
			goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: dir, content: content,
		})
		return code, stdout.String()
	}
	if code, out := call(home, "profile", "import", "oldfactory.json"); code != 0 {
		t.Fatalf("profile import: %s", out)
	}
	file := filepath.Join(outside, "overview.md")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"goal=Export", "goal-file=" + file}, "was given goal and goal-file: give only one of them"},
		{[]string{"goal-file=" + file, "issue=7"}, "was given goal-file and issue: give only one of them"},
		{[]string{"goal=Export", "issue=7"}, "was given goal and issue: give only one of them"},
		{[]string{"goal-file=" + filepath.Join(outside, "empty.md")}, "the file empty.md is empty"},
		{[]string{"goal-file="}, "goal-file needs the path of a Markdown or plain text file"},
	} {
		code, got := call(repo, append([]string{"run", "feature-intake", "out=" + out}, c.args...)...)
		if code == 0 || !strings.Contains(got, c.want) || strings.Contains(got, `"run_id"`) {
			t.Errorf("run %v = %d, %s; want %q and no run", c.args, code, got, c.want)
		}
	}

	code, got := call(repo, "run", "feature-intake", "out="+out, "goal-file="+file, "--foreground")
	var d struct {
		RunID  string `json:"run_id"`
		Result struct {
			Status string            `json:"status"`
			Params map[string]string `json:"params"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(got), &d); err != nil || code != 0 || d.Result.Status != "completed" {
		t.Fatalf("run with goal-file = %d, %s", code, got)
	}
	if data, _ := os.ReadFile(out); string(data) != overview {
		t.Errorf("the run's goal = %q, want the file's text with its line breaks %q", data, overview)
	}
	if d.Result.Params["goal"] != overview || d.Result.Params["goal-file"] != "overview.md" {
		t.Errorf("the run's params = %q; want the file's text and its name, not its path", d.Result.Params)
	}
	// The file changes, then goes: the rerun keeps the run's own text.
	writeFiles(t, outside, map[string]string{"overview.md": "something else\n"})
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if code, got := call(home, "rerun", d.RunID, "--foreground"); code != 0 || !strings.Contains(got, `"status":"completed"`) {
		t.Fatalf("rerun = %d, %s", code, got)
	}
	if data, _ := os.ReadFile(out); string(data) != overview {
		t.Errorf("the rerun's goal = %q, want the first run's text %q", data, overview)
	}
}
