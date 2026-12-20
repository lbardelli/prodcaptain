// Package doctortest seeds what doctor's checks read, for tests of code that
// runs them, such as run start.
package doctortest

import (
	"testing"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/doctor"
)

// CurrentReleases records, in home's cli-releases.json, each pinned CLI's own
// version as its newest release, found now. The newer-release check then
// finds no newer release, and asks no vendor for a day.
func CurrentReleases(t testing.TB, home string) {
	t.Helper()
	versions := map[string]string{}
	for provider, pin := range agentcli.Pins {
		versions[provider] = pin.Version
	}
	if err := doctor.RecordReleases(home, versions, time.Now()); err != nil {
		t.Fatal(err)
	}
}
