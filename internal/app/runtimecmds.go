package app

import (
	"strconv"
	"strings"

	"prodcaptain/internal/profile"
)

const (
	addTaskUsage = "prodcaptain profile add-task <id> [<profile>] --command=<command> [--timeout=<seconds>] [--runtime] [--service] [--ports=<port,...>] [--json]"
	runtimeUsage = "prodcaptain profile runtime lima|none [<profile>] [--network] [--cpus=<n>] [--memory=<GiB>] [--disk=<GiB>] [--json]"
)

// splitList is a flag's value of comma-separated items, each trimmed, the
// empty ones left out.
func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// namedProfile is the profile the command names, else the current
// checkout's.
func (a *app) namedProfile(home string, words []string, usage string) (*profile.Profile, error) {
	var p *profile.Profile
	var err error
	if len(words) > 0 {
		p, err = profile.Load(home, words[0])
	} else {
		top, gitErr := profile.Toplevel(a.env.dir)
		if gitErr != nil {
			return nil, errf(KindInvalidInput, "the current folder is not in a git checkout: name the profile with %s", usage)
		}
		p, err = profile.ForWorktree(home, top)
	}
	if err != nil {
		return nil, profileError(err)
	}
	return p, nil
}

// intFlag reads --name=<n>, a whole number of at least 1.
func intFlag(s, name, usage string) (int, bool, error) {
	v, ok := strings.CutPrefix(s, "--"+name+"=")
	if !ok {
		return 0, false, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 {
		return 0, true, errf(KindInvalidInput, "--%s takes a whole number of at least 1, not %q\nusage: %s", name, v, usage)
	}
	return n, true, nil
}

// taskAdded is what profile add-task reports.
type taskAdded struct {
	Profile string       `json:"profile"`
	Task    profile.Task `json:"task"`
	Added   bool         `json:"added"`
	Line    string       `json:"line"`
}

// profileAddTask runs `prodcaptain profile add-task` (J1.5): it adds one task
// to the profile, by default the current checkout's, as the operator gives
// it, such as a database reset. It only adds: the same task again changes
// nothing, and an invalid task, or an ID the profile holds with other values,
// is refused with its fix, the file unchanged. Only the operator runs it: no
// agent step is told of it or granted it.
func (a *app) profileAddTask(args []string) (any, error) {
	var words []string
	t := profile.Task{TimeoutS: profile.DefaultTimeoutS}
	hasCommand := false
	for i := 0; i < len(args); i++ {
		s := args[i]
		if v, ok, err := flagBool(s, "runtime"); ok {
			if err != nil {
				return nil, err
			}
			t.Runtime = v
			continue
		}
		if v, ok, err := flagBool(s, "service"); ok {
			if err != nil {
				return nil, err
			}
			t.Service = v
			continue
		}
		if n, ok, err := intFlag(s, "timeout", addTaskUsage); ok {
			if err != nil {
				return nil, err
			}
			t.TimeoutS = n
			continue
		}
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "--ports="):
			t.Ports = nil
			for _, v := range strings.Split(strings.TrimPrefix(s, "--ports="), ",") {
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil {
					return nil, errf(KindInvalidInput, "--ports takes the service's ports in the VM, separated by commas, not %q\nusage: %s", v, addTaskUsage)
				}
				t.Ports = append(t.Ports, n)
			}
		case strings.HasPrefix(s, "--command="):
			t.Command, hasCommand = strings.TrimPrefix(s, "--command="), true
		case s == "--command" && i+1 < len(args):
			i++
			t.Command, hasCommand = args[i], true
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "add-task does not take %s\nusage: %s", s, addTaskUsage)
		default:
			words = append(words, s)
		}
	}
	if len(words) < 2 || len(words) > 3 || words[0] != "add-task" {
		return nil, errf(KindInvalidInput, "add-task takes the task's ID, and optionally the profile's\nusage: %s", addTaskUsage)
	}
	if !hasCommand {
		return nil, &Error{Kind: KindInvalidInput, Message: "add-task needs the task's command", Next: "give it with --command=<command>, exactly as you would type it in the project's folder"}
	}
	t.ID = words[1]
	if err := profile.ValidateTask(t); err != nil {
		return nil, checkRefused(err)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	p, err := a.namedProfile(home, words[2:], addTaskUsage)
	if err != nil {
		return nil, err
	}
	added, err := profile.AddTask(home, p, t)
	if err != nil {
		return nil, checkRefused(err)
	}
	out := taskAdded{Profile: p.Path, Task: t, Added: added, Line: "The profile " + p.Path + " holds the task " + t.ID + "."}
	if !added {
		out.Line = "The profile " + p.Path + " already holds the task " + t.ID + ": nothing changed."
	}
	a.text("%s", out.Line)
	return out, nil
}

// runtimeSet is what profile runtime reports.
type runtimeSet struct {
	Profile string           `json:"profile"`
	Runtime *profile.Runtime `json:"runtime"`
	Line    string           `json:"line"`
}

// profileRuntime runs `prodcaptain profile runtime` (J1.5): lima gives the
// project its own Lima VM, prodcaptain-<project>, with Docker Engine, for its
// runtime checks and tasks (ADR-024), with the internet only with --network;
// none removes it, which is refused while a check or task runs in it. Only
// the operator runs it: no agent step is told of it or granted it.
func (a *app) profileRuntime(args []string) (any, error) {
	var words []string
	rt := profile.Runtime{Kind: profile.RuntimeLima}
	for _, s := range args {
		if v, ok, err := flagBool(s, "network"); ok {
			if err != nil {
				return nil, err
			}
			rt.Network = v
			continue
		}
		var size *int
		var name string
		switch {
		case strings.HasPrefix(s, "--cpus="):
			size, name = &rt.CPUs, "cpus"
		case strings.HasPrefix(s, "--memory="):
			size, name = &rt.MemoryGiB, "memory"
		case strings.HasPrefix(s, "--disk="):
			size, name = &rt.DiskGiB, "disk"
		}
		if size != nil {
			n, _, err := intFlag(s, name, runtimeUsage)
			if err != nil {
				return nil, err
			}
			*size = n
			continue
		}
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "runtime does not take %s\nusage: %s", s, runtimeUsage)
		default:
			words = append(words, s)
		}
	}
	if len(words) < 2 || len(words) > 3 || words[0] != "runtime" || (words[1] != profile.RuntimeLima && words[1] != "none") {
		return nil, errf(KindInvalidInput, "runtime takes lima or none, and optionally the profile\nusage: %s", runtimeUsage)
	}
	var set *profile.Runtime
	if words[1] == profile.RuntimeLima {
		set = &rt
	} else if rt != (profile.Runtime{Kind: profile.RuntimeLima}) {
		return nil, errf(KindInvalidInput, "runtime none takes no other setting\nusage: %s", runtimeUsage)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	p, err := a.namedProfile(home, words[2:], runtimeUsage)
	if err != nil {
		return nil, err
	}
	if err := profile.SetRuntime(home, p, set); err != nil {
		return nil, checkRefused(err)
	}
	out := runtimeSet{Profile: p.Path, Runtime: set}
	if set == nil {
		out.Line = "The profile " + p.Path + " has no runtime."
	} else {
		network := "no internet"
		if set.Network {
			network = "the internet"
		}
		cpus, memory, disk := set.Size()
		out.Line = "The profile " + p.Path + " has a Lima runtime, its VM prodcaptain-" + p.ID + " with " + strconv.Itoa(cpus) + " CPUs, " +
			strconv.Itoa(memory) + " GiB of memory, a " + strconv.Itoa(disk) + " GiB disk and " + network + "; a run creates the VM when a check first needs it."
	}
	a.text("%s", out.Line)
	return out, nil
}
