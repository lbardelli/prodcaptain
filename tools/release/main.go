// Command release builds, signs and publishes a ProdCaptain release on the
// operator's Mac (ADR-010). It is repository tooling and is not shipped.
//
//	go run ./tools/release build [-key <path>] -ios=<device type>,<runtime> -avd=<name> <tag>
//	go run ./tools/release publish <tag>
//
// build checks that the tag's SSH signature verifies against
// release/allowed_signers, that the tag is at origin/main and that the tree
// is clean. It then runs the profile's full check set, outside the check
// sandbox, so the tests the sandbox skips run, and lists each check's
// skipped tests; and the secret scan. It then runs the live tests of the
// device tools, on the simulator and the AVD -ios and -avd name, and of the
// agent CLIs, and refuses unless each one passed (#289). It builds the VSIX,
// then the binary; and writes
// the binary, its tarball and checksums.txt to dist/<tag>/, and signs
// checksums.txt with the release key.
//
// publish checks the tag's signature again, the signature of checksums.txt
// and the tarball's bytes, that the tag hasn't moved since build, that the
// acceptance report names the binary's sha256, and that no release exists
// for the tag. It then creates the GitHub release with the tarball,
// checksums.txt, its signature and the report. A beta's tag,
// vX.Y.Z-beta.N, and a test's, vX.Y.Z-test.N, are built the same way and
// published as a pre-release without a report.
//
// Each command refuses with a next action and writes nothing outside
// dist/<tag>/, except what the checks and the VSIX build write in the
// ignored build folders. Both can be run again.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"prodcaptain/internal/profile"
)

func main() {
	if os.Getenv(leaderEnv) != "" {
		os.Exit(lead(os.Args[1:]))
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage:
  go run ./tools/release build [-key <path>] -ios=<device type>,<runtime> -avd=<name> <tag>
  go run ./tools/release publish <tag>`

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "build" && args[0] != "publish") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var key, ios, avd string
	if cmd == "build" {
		def := ""
		if home, err := os.UserHomeDir(); err == nil {
			def = filepath.Join(home, ".ssh", "prodcaptain_release")
		}
		fs.StringVar(&key, "key", def, "the release key's private half")
		fs.StringVar(&ios, "ios", "", "the iOS simulator TestDevicesLive runs on: <device type>,<runtime>")
		fs.StringVar(&avd, "avd", "", "the Android AVD TestDevicesLive runs on")
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "release:", err)
		return 1
	}
	top, err := profile.Toplevel(wd)
	if err != nil {
		fmt.Fprintln(stderr, "release: run it in the repository's checkout:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	t := &Tool{Dir: top, Out: stdout, Key: key, IOS: ios, AVD: avd}
	if cmd == "build" {
		err = t.Build(ctx, fs.Arg(0))
	} else {
		err = t.Publish(ctx, fs.Arg(0))
	}
	var r *Refusal
	switch {
	case errors.As(err, &r):
		fmt.Fprintf(stderr, "release %s refused: %s\nnext: %s\n", cmd, r.Message, r.Next)
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "release %s failed: %v\n", cmd, err)
		return 1
	}
	return 0
}
