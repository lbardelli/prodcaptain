package profile

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
)

// J1.5: the operator gives a project a runtime and tasks, and checks that
// run in it after their setup tasks. A runtime check or task with no
// runtime, a setup task the profile lacks, a service that isn't a runtime
// task, or removing a runtime a check uses, is refused with its fix, and the
// file stays as it was. A profile with none of these has no runtime.
func TestRuntimeTasksAndRuntimeChecks(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeProfile(t, home, "p", `{"version": 1, "id": "p", "worktree": "/tmp/p", "lifecycle": "active", "context": {"docs": []}, "github": {"repo": "o/p", "base_branch": "main"},
  "checks": [{"id": "lint", "command": "make lint", "required": true, "timeout_s": 60}]}`)
	p, err := Load(home, "p")
	if err != nil {
		t.Fatal(err)
	}
	if rt, err := p.Runtime(); rt != nil || err != nil {
		t.Fatalf("Runtime = %+v, %v; want none", rt, err)
	}
	unchanged := func(why string) {
		t.Helper()
		data, err := os.ReadFile(p.Path)
		if err != nil || !bytes.Equal(data, p.Doc) {
			t.Errorf("%s: the file changed", why)
		}
	}
	reset := Task{ID: "db-reset", Command: "make db-reset", TimeoutS: 120, Runtime: true}
	if _, err := AddTask(home, p, reset); err == nil || !strings.Contains(err.Error(), "needs the profile's runtime") {
		t.Errorf("a runtime task with no runtime: %v; want a refusal", err)
	}
	unchanged("a runtime task with no runtime")
	if err := ValidateTask(Task{ID: "db", Command: "make db", TimeoutS: 60, Service: true}); err == nil || !strings.Contains(err.Error(), "--runtime") {
		t.Errorf("a service outside the runtime: %v; want a refusal naming --runtime", err)
	}

	if err := SetRuntime(home, p, &Runtime{Kind: RuntimeLima, MemoryGiB: 12}); err != nil {
		t.Fatalf("SetRuntime: %v", err)
	}
	if rt, err := p.Runtime(); err != nil || rt == nil || rt.Network || rt.MemoryGiB != 12 {
		t.Fatalf("Runtime = %+v, %v; want lima with 12 GiB and no network", rt, err)
	} else if cpus, memory, disk := rt.Size(); cpus != DefaultRuntimeCPUs || memory != 12 || disk != DefaultRuntimeDiskGiB {
		t.Errorf("Size = %d, %d, %d; want the defaults but the memory given", cpus, memory, disk)
	}
	if added, err := AddTask(home, p, reset); err != nil || !added {
		t.Fatalf("AddTask = %t, %v; want it added", added, err)
	}
	if added, err := AddTask(home, p, reset); err != nil || added {
		t.Errorf("the same task again = %t, %v; want nothing changed", added, err)
	}
	if _, err := AddTask(home, p, Task{ID: "DB-Reset", Command: "other", TimeoutS: 1}); err == nil || !strings.Contains(err.Error(), "other values") {
		t.Errorf("another task with the ID: %v; want a refusal", err)
	}
	// A service's ports, which a mobile check reaches on the Mac: only a
	// service has them, each a port once; the fix its refusal names adds it.
	backend := Task{ID: "backend", Command: "supabase start", TimeoutS: 300, Runtime: true, Ports: []int{54321}}
	for _, bad := range []Task{backend, {ID: "b", Command: "c", TimeoutS: 1, Runtime: true, Service: true, Ports: []int{70000}},
		{ID: "b", Command: "c", TimeoutS: 1, Runtime: true, Service: true, Ports: []int{8081, 8081}}} {
		if _, err := AddTask(home, p, bad); err == nil {
			t.Errorf("the task %+v: want a refusal", bad)
		}
	}
	if err := ValidateTask(backend); err == nil || !strings.Contains(err.Error(), "add --service --runtime") {
		t.Errorf("ports on a task that is not a service: %v; want a refusal naming --service", err)
	}
	unchanged("an invalid task's ports")
	backend.Service = true
	if added, err := AddTask(home, p, backend); err != nil || !added {
		t.Fatalf("the backend service with its port: %t, %v; want it added", added, err)
	}
	if added, err := AddTask(home, p, backend); err != nil || added {
		t.Errorf("the same service again = %t, %v; want nothing changed", added, err)
	}
	if tasks, _ := p.Tasks(); len(tasks) != 2 || !slices.Equal(tasks[1].Ports, []int{54321}) {
		t.Errorf("the tasks as read back = %+v; want the backend's port", tasks)
	}
	edited := t.TempDir()
	writeProfile(t, edited, "q", `{"version": 1, "id": "q", "worktree": "/tmp/q", "lifecycle": "active", "context": {"docs": []}, "runtime": {"kind": "lima"},
  "tasks": [{"id": "db", "command": "c", "timeout_s": 1, "runtime": true, "ports": [5432]}]}`)
	if _, err := Load(edited, "q"); err == nil || !strings.Contains(err.Error(), "ports") {
		t.Errorf("a profile edited to give ports to a task that is not a service: %v; want it invalid", err)
	}

	if _, err := AddChecks(home, p, []Check{{ID: "sql", Command: "make test-db", Required: true, TimeoutS: 60, Runtime: true, Setup: []string{"seed"}}}); err == nil || !strings.Contains(err.Error(), "must name one of the profile's tasks") {
		t.Errorf("an unknown setup task: %v; want a refusal", err)
	}
	unchanged("an unknown setup task")
	sql := Check{ID: "sql", Command: "make test-db", Required: true, TimeoutS: 60, Runtime: true, Setup: []string{"db-reset"}, Artifacts: []string{"reports/sql"}}
	if added, err := AddChecks(home, p, []Check{sql}); err != nil || len(added) != 1 {
		t.Fatalf("AddChecks = %+v, %v; want sql added", added, err)
	}
	list, _ := p.Checks()
	if got := list[len(list)-1]; got.ID != "sql" || !got.Runtime || len(got.Setup) != 1 || got.Setup[0] != "db-reset" || len(got.Artifacts) != 1 {
		t.Errorf("the check as read back = %+v; want its runtime, setup and artifacts", got)
	}
	if added, err := AddChecks(home, p, []Check{sql}); err != nil || len(added) != 0 {
		t.Errorf("the same check again = %+v, %v; want nothing added", added, err)
	}
	if err := ValidateCheck(Check{ID: "x", Command: "c", TimeoutS: 1, Runtime: true, Network: true}); err == nil {
		t.Error("a runtime check with --network: want a refusal")
	}
	if err := ValidateCheck(Check{ID: "x", Command: "c", TimeoutS: 1, Artifacts: []string{"../out"}}); err == nil {
		t.Error("an artifact outside the worktree: want a refusal")
	}

	if err := SetRuntime(home, p, nil); err == nil || !strings.Contains(err.Error(), "check sql") || !strings.Contains(err.Error(), "task db-reset") {
		t.Errorf("removing a runtime in use: %v; want a refusal naming its users", err)
	}
	unchanged("removing a runtime in use")
	if err := SetRuntime(home, p, &Runtime{Kind: "docker"}); err == nil {
		t.Error("a runtime kind ProdCaptain doesn't run: want a refusal")
	}
}
