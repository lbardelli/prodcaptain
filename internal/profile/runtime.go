package profile

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/schema"
)

// RuntimeLima is the one runtime kind: a dedicated Lima VM with its own
// Docker Engine (ADR-024).
const RuntimeLima = "lima"

// The VM's size when the profile gives none: what the proof on a real Mac
// used (ADR-024, Proof).
const (
	DefaultRuntimeCPUs      = 6
	DefaultRuntimeMemoryGiB = 8
	DefaultRuntimeDiskGiB   = 60
)

// Runtime is a profile's runtime (ADR-024): the project's own VM, which its
// runtime checks and tasks, and `prodcaptain exec`, run in. Load has
// validated it.
type Runtime struct {
	// Kind is RuntimeLima.
	Kind string `json:"kind"`
	// Network lets the guest reach the internet, as to pull images. Without
	// it the guest reaches only its own services.
	Network bool `json:"network,omitempty"`
	// CPUs, MemoryGiB and DiskGiB size the VM; 0 is the default.
	CPUs int `json:"cpus,omitempty"`
	// MemoryGiB is the VM's memory, in GiB.
	MemoryGiB int `json:"memory_gib,omitempty"`
	// DiskGiB is the VM's disk, in GiB, which also holds the image cache.
	DiskGiB int `json:"disk_gib,omitempty"`
}

// Size is the runtime's CPUs, memory and disk, with the defaults filled in.
func (r Runtime) Size() (cpus, memoryGiB, diskGiB int) {
	cpus, memoryGiB, diskGiB = r.CPUs, r.MemoryGiB, r.DiskGiB
	if cpus == 0 {
		cpus = DefaultRuntimeCPUs
	}
	if memoryGiB == 0 {
		memoryGiB = DefaultRuntimeMemoryGiB
	}
	if diskGiB == 0 {
		diskGiB = DefaultRuntimeDiskGiB
	}
	return cpus, memoryGiB, diskGiB
}

// Task is an operation the operator registers (ADR-024), such as a database
// reset: `prodcaptain task <id>` runs it during an edit step, and
// certification runs the setup tasks of a check before it. Load has
// validated it.
type Task struct {
	// ID names the task on the command line.
	ID string `json:"id"`
	// Command is what the task runs, in the worktree, or in its copy in the
	// guest for a runtime task.
	Command string `json:"command"`
	// TimeoutS is how long the task may run; a service task's is how long
	// its start may take.
	TimeoutS int `json:"timeout_s"`
	// Runtime runs the task in the project's VM; any other runs under the
	// seatbelt, as a check does.
	Runtime bool `json:"runtime,omitempty"`
	// Service keeps the task running, such as a database, until the run
	// stops it.
	Service bool `json:"service,omitempty"`
	// Ports are the ports a service task listens on in the VM, such as
	// Metro's or the backend's: when a mobile check runs, the run forwards
	// each to a port of the Mac's 127.0.0.1 it picks (ADR-025).
	Ports []int `json:"ports,omitempty"`
}

// Runtime is the profile's runtime, nil when it has none: then nothing of the
// project runs in a VM, and the profile works as before ADR-024.
func (p *Profile) Runtime() (*Runtime, error) {
	var shape struct {
		Runtime *Runtime `json:"runtime"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return nil, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return shape.Runtime, nil
}

// Tasks are the profile's tasks, in its order.
func (p *Profile) Tasks() ([]Task, error) {
	var shape struct {
		Tasks []Task `json:"tasks"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return nil, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return shape.Tasks, nil
}

// TaskByID is the profile's task named id.
func TaskByID(list []Task, id string) (Task, error) {
	var ids []string
	for _, t := range list {
		if t.ID == id {
			return t, nil
		}
		ids = append(ids, t.ID)
	}
	if len(ids) == 0 {
		return Task{}, fmt.Errorf("the profile has no task %q, nor any other: the operator adds one with prodcaptain profile add-task", id)
	}
	return Task{}, fmt.Errorf("the profile has no task %q; its tasks are: %s", id, strings.Join(ids, ", "))
}

// ValidateTask refuses a task the operator gives that no profile may hold: an
// ID that isn't one word, an empty command, a timeout under 1 second, or a
// service that doesn't run in the runtime. The rest is the profile's schema.
func ValidateTask(t Task) error {
	refuse := func(message, fix string) error { return &CheckError{ID: t.ID, Message: message, Fix: fix} }
	switch {
	case strings.TrimSpace(t.ID) == "":
		return refuse("the task has no ID", "give it a short ID, such as db-reset")
	case !checkIDRe.MatchString(t.ID):
		return refuse(fmt.Sprintf("the task ID %q is not one word", t.ID), "use only letters, digits, dots, hyphens and underscores, starting with a letter or digit")
	case strings.TrimSpace(t.Command) == "":
		return refuse("the task "+t.ID+" has no command", "give the exact command that runs it, as you would type it in the project's folder")
	case t.TimeoutS < 1:
		return refuse(fmt.Sprintf("the task %s has the timeout %d", t.ID, t.TimeoutS), "give its timeout as a whole number of seconds, at least 1")
	case t.Service && !t.Runtime:
		return refuse("the task "+t.ID+" is a service that doesn't run in the runtime", "add --runtime: a service runs in the project's VM, which the run stops")
	case len(t.Ports) > 0 && !t.Service:
		return refuse("the task "+t.ID+" has ports and is not a service", "add --service --runtime, or leave out --ports: only a service's ports are forwarded to the Mac")
	}
	for i, port := range t.Ports {
		if port < 1 || port > 65535 {
			return refuse(fmt.Sprintf("the task %s has the port %d", t.ID, port), "give each port as a whole number from 1 to 65535")
		}
		if slices.Contains(t.Ports[:i], port) {
			return refuse(fmt.Sprintf("the task %s names the port %d twice", t.ID, port), "name each port once")
		}
	}
	return nil
}

// changeDoc changes the profile p's document, under its lock, with change,
// validates the result as a profile and writes it; a refusal leaves the file
// as it was. It refreshes p.
func changeDoc(home string, p *Profile, change func(doc map[string]any) error) error {
	var written []byte
	err := update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, fs.ErrNotExist)
		}
		dec := json.NewDecoder(strings.NewReader(string(old)))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		if err := change(doc); err != nil {
			return nil, err
		}
		out, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := schema.Validate(nil, "profile-1", out); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		written = out
		return out, nil
	})
	if err != nil {
		return err
	}
	p.Doc = written
	return nil
}

// SetRuntime gives the profile p the runtime rt, in place of any it had
// (prodcaptain profile runtime, J1.5); nil removes it, which is refused while a
// check or task runs in it.
func SetRuntime(home string, p *Profile, rt *Runtime) error {
	if rt != nil && rt.Kind != RuntimeLima {
		return &CheckError{Message: fmt.Sprintf("the runtime %q is not one ProdCaptain runs", rt.Kind), Fix: "give " + RuntimeLima + ", a dedicated Lima VM with its own Docker Engine"}
	}
	return changeDoc(home, p, func(doc map[string]any) error {
		if rt == nil {
			if users := runtimeUsers(doc); len(users) > 0 {
				return &CheckError{Message: "the runtime is in use by " + strings.Join(users, ", "),
					Fix: "remove their runtime setting in " + p.Path + " first, or keep the runtime"}
			}
			delete(doc, "runtime")
			return nil
		}
		entry := map[string]any{"kind": rt.Kind, "network": rt.Network}
		if rt.CPUs > 0 {
			entry["cpus"] = rt.CPUs
		}
		if rt.MemoryGiB > 0 {
			entry["memory_gib"] = rt.MemoryGiB
		}
		if rt.DiskGiB > 0 {
			entry["disk_gib"] = rt.DiskGiB
		}
		doc["runtime"] = entry
		return nil
	})
}

// runtimeUsers names the checks and tasks of doc that run in the runtime.
func runtimeUsers(doc map[string]any) []string {
	var users []string
	for _, key := range []string{"checks", "tasks"} {
		list, _ := doc[key].([]any)
		for _, item := range list {
			m, _ := item.(map[string]any)
			if m["runtime"] == true {
				users = append(users, strings.TrimSuffix(key, "s")+" "+fmt.Sprint(m["id"]))
			}
		}
	}
	return users
}

// AddTask adds the task t to the profile p, after its own (prodcaptain profile
// add-task, J1.5). It only adds: the same task again changes nothing, and
// reports false; a task whose ID the profile holds with other values is
// refused, as is an invalid one, and the file stays as it was.
func AddTask(home string, p *Profile, t Task) (bool, error) {
	if err := ValidateTask(t); err != nil {
		return false, err
	}
	have, err := p.Tasks()
	if err != nil {
		return false, err
	}
	for _, h := range have {
		if strings.EqualFold(h.ID, t.ID) {
			if h.ID == t.ID && h.Command == t.Command && h.TimeoutS == t.TimeoutS && h.Runtime == t.Runtime && h.Service == t.Service && slices.Equal(h.Ports, t.Ports) {
				return false, nil
			}
			return false, &CheckError{ID: t.ID, Message: "the profile " + p.Path + " already has a task " + h.ID + " with other values",
				Fix: "choose another ID; to change that task, edit it in " + p.Path}
		}
	}
	err = changeDoc(home, p, func(doc map[string]any) error {
		list, _ := doc["tasks"].([]any)
		entry := map[string]any{"id": t.ID, "command": t.Command, "timeout_s": t.TimeoutS}
		if t.Runtime {
			entry["runtime"] = true
		}
		if t.Service {
			entry["service"] = true
		}
		if len(t.Ports) > 0 {
			entry["ports"] = t.Ports
		}
		doc["tasks"] = append(list, entry)
		return nil
	})
	return err == nil, err
}
