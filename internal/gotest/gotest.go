// Package gotest reads the output of `go test -json` as it is written: it
// passes the tests' output on as text, as `go test` prints it without -json,
// and records how each test ended, so a check's skipped tests can be counted
// and named (#289), and the release tool can tell a live test that passed
// from one that was skipped or didn't run.
package gotest

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
)

// Format is the one output format whose skipped tests ProdCaptain reads: a
// check's "skips" value for a command that runs `go test -json`.
const Format = "go-test-json"

// Stream is an io.Writer for the output of `go test -json`. Each line that is
// a test2json event has its Output written to Text; any other line, such as
// what the go command prints on stderr, is written as it is. Call Flush once
// the command has ended.
type Stream struct {
	Text io.Writer

	buf    []byte
	events int
	ended  map[string]string // test → its last action: pass, fail or skip
	order  []string
	err    error
}

// event is one line of `go test -json`, as test2json writes it.
type event struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// Write reads p, line by line.
func (s *Stream) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	s.buf = append(s.buf, p...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			break
		}
		line := s.buf[:i+1]
		s.buf = s.buf[i+1:]
		if s.err = s.line(line); s.err != nil {
			return 0, s.err
		}
	}
	return len(p), nil
}

// Flush reads what is left after the last newline.
func (s *Stream) Flush() error {
	if s.err != nil || len(s.buf) == 0 {
		return s.err
	}
	line := s.buf
	s.buf = nil
	s.err = s.line(line)
	return s.err
}

func (s *Stream) line(line []byte) error {
	var e event
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &e) == nil && e.Action != "" {
		s.events++
		if e.Test != "" {
			switch e.Action {
			case "pass", "fail", "skip":
				name := Name(e.Package, e.Test)
				if s.ended == nil {
					s.ended = map[string]string{}
				}
				if _, seen := s.ended[name]; !seen {
					s.order = append(s.order, name)
				}
				s.ended[name] = e.Action
			}
		}
		if e.Output == "" || s.Text == nil {
			return nil
		}
		_, err := io.WriteString(s.Text, e.Output)
		return err
	}
	if s.Text == nil {
		return nil
	}
	_, err := s.Text.Write(line)
	return err
}

// Name is a test's name in a list: the test, then its package.
func Name(pkg, test string) string {
	if pkg == "" {
		return test
	}
	return test + " (" + pkg + ")"
}

// Read reports whether the output held any `go test -json` event: with none,
// it wasn't that format, and its skipped tests are unknown.
func (s *Stream) Read() bool { return s.events > 0 }

// Result is how the top-level test named test ended, in whichever package:
// pass, fail or skip, or "" when it never ended. A failure in any package
// wins over a pass or a skip in another.
func (s *Stream) Result(test string) string {
	got := ""
	for _, name := range s.order {
		if name != test && !strings.HasPrefix(name, test+" (") {
			continue
		}
		if r := s.ended[name]; got == "" || r == "fail" || got == "skip" && r == "pass" {
			got = r
		}
	}
	return got
}

// Skipped are the tests that were skipped, in the order they ended.
func (s *Stream) Skipped() []string {
	out := []string{}
	for _, name := range s.order {
		if s.ended[name] == "skip" {
			out = append(out, name)
		}
	}
	return out
}

// Skips are a check's skipped tests, as its result records them: known, with
// each one's name, or unknown, with why. Unknown is never none.
type Skips struct {
	Known  bool     `json:"known"`
	Tests  []string `json:"tests"`
	Reason string   `json:"reason,omitempty"`
}

// The reasons a check's skipped tests are unknown.
const (
	NoFormat   = "the check names no format of its output to read them from"
	Unreadable = "its output holds no `go test -json` event to read them from"
	NotRecord  = "its result has no record of them"
)

// Of are the skipped tests of a check whose output format is format, read
// by stream (nil when it wasn't read): unknown unless format is Format and
// the stream read its events.
func Of(format string, stream *Stream) Skips {
	switch {
	case format != Format || stream == nil:
		return Skips{Tests: []string{}, Reason: NoFormat}
	case !stream.Read():
		return Skips{Tests: []string{}, Reason: Unreadable}
	}
	return Skips{Known: true, Tests: stream.Skipped()}
}

// Unknown are skipped tests that can't be known, for reason.
func Unknown(reason string) Skips { return Skips{Tests: []string{}, Reason: reason} }

// String is the skipped tests on one line: "none skipped", their count and
// names, or unknown and why.
func (s Skips) String() string {
	switch {
	case !s.Known:
		return "skipped tests unknown: " + s.Reason
	case len(s.Tests) == 0:
		return "no test skipped"
	case len(s.Tests) == 1:
		return "1 test skipped: " + s.Tests[0]
	}
	return strconv.Itoa(len(s.Tests)) + " tests skipped: " + strings.Join(s.Tests, ", ")
}
