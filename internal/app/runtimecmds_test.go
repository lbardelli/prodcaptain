package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/profile"
)

// J1.5: the operator sets up the project's runtime, a task and a runtime
// check with its setup task through the CLI; an invalid value or an unknown
// task is refused with its fix, and the profile stays as it was. task and
// exec run only through a run's check service.
func TestProfileRuntimeAndTasks(t *testing.T) {
	t.Parallel()
	w := newApproveWorld(t, profile.LifecycleActive)
	file := filepath.Join(w.vars["PRODCAPTAIN_HOME"], "projects", "demo.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if d := w.call(t, "profile", "add-task", "db-reset", "--command=make db-reset", "--runtime"); d.Error == nil || !strings.Contains(d.Error.Message, "runtime") {
		t.Errorf("a runtime task with no runtime: %+v; want a refusal", d.Error)
	}
	if d := w.call(t, "profile", "runtime", "docker"); d.Error == nil || d.Error.Kind != KindInvalidInput {
		t.Errorf("an unknown runtime: %+v; want a usage refusal", d.Error)
	}
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Error("a refusal changed the profile")
	}

	d := w.call(t, "profile", "runtime", "lima", "--memory=12")
	var set runtimeSet
	if d.Error != nil || json.Unmarshal(d.Result, &set) != nil || set.Runtime == nil || set.Runtime.MemoryGiB != 12 || set.Runtime.Network ||
		!strings.Contains(set.Line, "prodcaptain-demo") {
		t.Fatalf("runtime lima: %+v %s; want the VM with 12 GiB and no internet", d.Error, d.Result)
	}
	d = w.call(t, "profile", "add-task", "db-reset", "--command=make db-reset", "--timeout=120", "--runtime")
	var task taskAdded
	if d.Error != nil || json.Unmarshal(d.Result, &task) != nil || !task.Added || task.Task.TimeoutS != 120 || !task.Task.Runtime {
		t.Fatalf("add-task: %+v %s; want db-reset added", d.Error, d.Result)
	}
	if d := w.call(t, "profile", "add-check", "sql", "--command=make test-db", "--runtime", "--setup=seed"); d.Error == nil || !strings.Contains(d.Error.Message, "tasks") {
		t.Errorf("an unknown setup task: %+v; want a refusal", d.Error)
	}
	d = w.call(t, "profile", "add-check", "sql", "--command=make test-db", "--runtime", "--setup=db-reset", "--artifacts=reports/sql.xml")
	var added checkAdded
	if d.Error != nil || json.Unmarshal(d.Result, &added) != nil || !added.Added || !added.Check.Runtime || len(added.Check.Setup) != 1 || len(added.Check.Artifacts) != 1 {
		t.Fatalf("add-check --runtime: %+v %s; want sql added with its setup and artifact", d.Error, d.Result)
	}
	if d := w.call(t, "profile", "runtime", "none"); d.Error == nil || !strings.Contains(d.Error.Message, "in use") {
		t.Errorf("removing the runtime sql uses: %+v; want a refusal", d.Error)
	}

	// Outside a run's edit step there is no check service.
	for _, args := range [][]string{{"task", "db-reset"}, {"exec", "--", "make", "test"}} {
		if d := w.call(t, args...); d.Error == nil || d.Error.Kind != KindCheckRefused || !strings.Contains(d.Error.Message, "no check service") {
			t.Errorf("%s outside a run: %+v; want it refused", args[0], d.Error)
		}
	}
	if d := w.call(t, "exec", "make"); d.Error == nil || d.Error.Kind != KindInvalidInput {
		t.Errorf("exec with no --: %+v; want a usage refusal", d.Error)
	}
}
