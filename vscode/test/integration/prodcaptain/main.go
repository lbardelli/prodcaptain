// Command prodcaptain, here, is the binary the extension's integration tests
// run where the seatbelt can't nest, as inside a check's own sandbox
// (ADR-014, Nesting). An editing run's preflight probes the check sandbox and
// would refuse there, so its self-test is taken to hold. The rest is the real
// command. Elsewhere the tests build cmd/prodcaptain.
package main

import (
	"context"
	"os"

	"prodcaptain/internal/app"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/factory/sandbox"
)

func main() {
	doctor.UseSandboxSelfTest(func(context.Context) ([]sandbox.Boundary, error) {
		return []sandbox.Boundary{{Name: "network", Held: true}}, nil
	})
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
