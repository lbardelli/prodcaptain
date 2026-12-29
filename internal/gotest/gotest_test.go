package gotest

import (
	"slices"
	"strings"
	"testing"
)

// output is `go test -json` output as the go command writes it: events, a
// package with no test files, a subtest, and a line on stderr.
const output = `{"Action":"start","Package":"p/a"}
{"Action":"run","Package":"p/a","Test":"TestPass"}
{"Action":"output","Package":"p/a","Test":"TestPass","Output":"=== RUN   TestPass\n"}
{"Action":"output","Package":"p/a","Test":"TestPass","Output":"--- PASS: TestPass (0.00s)\n"}
{"Action":"pass","Package":"p/a","Test":"TestPass"}
{"Action":"run","Package":"p/a","Test":"TestSeatbelt"}
{"Action":"output","Package":"p/a","Test":"TestSeatbelt","Output":"--- SKIP: TestSeatbelt (0.00s)\n"}
{"Action":"skip","Package":"p/a","Test":"TestSeatbelt"}
{"Action":"run","Package":"p/a","Test":"TestTable/case"}
{"Action":"skip","Package":"p/a","Test":"TestTable/case"}
{"Action":"pass","Package":"p/a","Test":"TestTable"}
{"Action":"output","Package":"p/a","Output":"ok  \tp/a\t0.01s\n"}
{"Action":"pass","Package":"p/a"}
go: downloading example.com/x v1.0.0
{"Action":"skip","Package":"p/none"}
{"Action":"run","Package":"p/b","Test":"TestBroken"}
{"Action":"fail","Package":"p/b","Test":"TestBroken"}
`

// write feeds text to s in pieces that split lines, as a pipe does.
func write(t *testing.T, s *Stream, text string) {
	t.Helper()
	for len(text) > 0 {
		n := min(7, len(text))
		if _, err := s.Write([]byte(text[:n])); err != nil {
			t.Fatal(err)
		}
		text = text[n:]
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamShowsTextAndNamesSkippedTests(t *testing.T) {
	t.Parallel()
	var text strings.Builder
	s := &Stream{Text: &text}
	write(t, s, output)
	want := "=== RUN   TestPass\n--- PASS: TestPass (0.00s)\n--- SKIP: TestSeatbelt (0.00s)\nok  \tp/a\t0.01s\ngo: downloading example.com/x v1.0.0\n"
	if text.String() != want {
		t.Errorf("text is\n%q\nwant\n%q", text.String(), want)
	}
	// A package with no test files is not a skipped test.
	skips := Of(Format, s)
	if wantSkips := []string{"TestSeatbelt (p/a)", "TestTable/case (p/a)"}; !skips.Known || !slices.Equal(skips.Tests, wantSkips) {
		t.Errorf("skips are %+v, want known %q", skips, wantSkips)
	}
	if got := skips.String(); got != "2 tests skipped: TestSeatbelt (p/a), TestTable/case (p/a)" {
		t.Errorf("skips say %q", got)
	}
	for test, want := range map[string]string{"TestPass": "pass", "TestSeatbelt": "skip", "TestBroken": "fail", "TestTable": "pass", "TestNone": ""} {
		if got := s.Result(test); got != want {
			t.Errorf("Result(%s) = %q, want %q", test, got, want)
		}
	}
}

// Skipped tests are unknown, never none, when the check names no format or
// its output holds no event; known and none when every test ran.
func TestSkipsUnknownIsNeverNone(t *testing.T) {
	t.Parallel()
	plain := &Stream{}
	write(t, plain, "ok  \tp/a\t0.01s\nPASS\n")
	ran := &Stream{}
	write(t, ran, `{"Action":"pass","Package":"p","Test":"TestA"}`+"\n")
	for _, c := range []struct {
		name   string
		skips  Skips
		known  bool
		saying string
	}{
		{"no format", Of("", nil), false, "skipped tests unknown: " + NoFormat},
		{"other output", Of(Format, plain), false, "skipped tests unknown: " + Unreadable},
		{"none skipped", Of(Format, ran), true, "no test skipped"},
	} {
		if c.skips.Known != c.known || c.skips.String() != c.saying || c.skips.Tests == nil {
			t.Errorf("%s: %+v says %q, want known %v saying %q", c.name, c.skips, c.skips.String(), c.known, c.saying)
		}
	}
}
