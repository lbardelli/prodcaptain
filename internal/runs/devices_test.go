package runs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/devices/devicestest"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
)

// ADR-025: stop and abandon of a run whose driver crashed shut down exactly
// the simulator and the emulator its devices.json records, before they
// settle it, and drop the record; nothing else is shut down.
func TestStopAndAbandonStopTheRecordedDevices(t *testing.T) {
	t.Parallel()
	for _, settle := range []struct {
		name string
		do   func(dir string) (Info, error)
		want string
	}{
		{"stop", Stop, Stopped},
		{"abandon", func(dir string) (Info, error) { r, err := Abandon(dir); return r.Info, err }, Abandoned},
	} {
		t.Run(settle.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			dir := f.create(t, gateFlow("x"), nil)
			info, err := Launch(dir, LaunchOptions{Wait: true})
			wantStatus(t, info, err, string(model.ParkBlocked))

			// The driver crashed with the run's simulator booted and its
			// emulator running, and the operator's simulator booted.
			stub := devicestest.New(t)
			stub.Set(t, "devices.json", `{"devices":{"`+devicestest.Runtime+`":[`+
				`{"udid":"RUN-UDID","name":"prodcaptain-sample","state":"Booted","isAvailable":true,"lastBootedAt":"`+devicestest.BootedAt+`"},`+
				`{"udid":"OPERATOR-UDID","name":"iPhone 17","state":"Booted","isAvailable":true,"lastBootedAt":"`+devicestest.BootedAt+`"}]}}`)
			pid := stub.StartEmulator(t, 5554)
			identity, err := interactive.ReadProcessIdentity(pid)
			if err != nil {
				t.Fatal(err)
			}
			rec, _ := json.Marshal(devices.Record{V: 1,
				IOS: &devices.IOSRecord{Xcrun: stub.Xcrun, UDID: "RUN-UDID", Name: "prodcaptain-sample", Booted: true, LastBootedAt: devicestest.BootedAt},
				Android: &devices.AndroidRecord{Emulator: stub.Emulator, ADB: stub.ADB, AVD: "Pixel_8_API_35", Serial: "emulator-5554", Port: 5554,
					PID: pid, Identity: identity}})
			if err := os.WriteFile(filepath.Join(dir, devices.RecordFile), rec, 0o600); err != nil {
				t.Fatal(err)
			}

			info, err = settle.do(dir)
			wantStatus(t, info, err, settle.want)
			for _, want := range []string{"xcrun simctl shutdown RUN-UDID", "adb -s emulator-5554 emu kill"} {
				if !stub.Called(t, want) {
					t.Errorf("%s did not run %q; calls:\n%s", settle.name, want, strings.Join(stub.Calls(t), "\n"))
				}
			}
			for _, c := range stub.Calls(t) {
				if (strings.Contains(c, "shutdown") && c != "xcrun simctl shutdown RUN-UDID") || (strings.Contains(c, "emu kill") && c != "adb -s emulator-5554 emu kill") {
					t.Errorf("%s stopped a device the run didn't record: %q", settle.name, c)
				}
			}
			if interactive.ProcessIdentityMatches(pid, identity) && syscall.Kill(pid, 0) == nil {
				t.Errorf("%s left the run's emulator %d running", settle.name, pid)
			}
			if _, err := os.Stat(filepath.Join(dir, devices.RecordFile)); !os.IsNotExist(err) {
				t.Errorf("%s left devices.json: %v", settle.name, err)
			}
		})
	}
}
