package checks

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The probe passes with a real Codex, named by PRODCAPTAIN_LIVE_CODEX, and a
// prodcaptain built from this tree, by PRODCAPTAIN_LIVE_PROBE: no stub shows
// that the pin's command line is the one ProbeCodex runs.
func TestProbeCodexLive(t *testing.T) {
	codex, exe := os.Getenv("PRODCAPTAIN_LIVE_CODEX"), os.Getenv("PRODCAPTAIN_LIVE_PROBE")
	if codex == "" || exe == "" {
		t.Skip("set PRODCAPTAIN_LIVE_CODEX and PRODCAPTAIN_LIVE_PROBE to run it")
	}
	if out, err := exec.Command(codex, "--version").CombinedOutput(); err != nil { // #nosec G204
		t.Fatalf("%v: %s", err, out)
	}
	dir, err := os.MkdirTemp("/private/tmp", "pcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "a.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go acceptAll(l)
	if err := probeCodexWith(t.Context(), codex, exe, socket); err != nil {
		t.Fatal(err)
	}
}
