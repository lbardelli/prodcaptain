package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/runs"
)

// commands are the CLI's commands, each with the subcommands it takes, and
// the only names the dispatcher accepts: a command missing here is refused
// as unknown, and a subcommand missing here is refused by its command (P23,
// ADR-006). The extension runs nothing else, so every action a view model
// allows must name one of them (isCommand).
var commands = map[string][]string{
	"version":     nil,
	"doctor":      nil,
	"home":        nil,
	"contracts":   nil,
	"pick":        {"issues", "prs", "milestones"},
	"text-file":   nil,
	"install-cli": nil,
	"update":      nil,
	"extension":   {"install"},
	"skills":      {"link"},
	"acceptance":  {"run", "verify"},
	"account":     {"status", "add", "remove", "login", "order"},
	"profile":     {"import", "show", "add-check", "add-task", "runtime", "devices", "set"},
	"config":      {"get", "set"},
	"dismiss":     {"newer-release"},
	"run":         nil,
	"runs":        nil,
	"status":      nil,
	"watch":       nil,
	"stop":        nil,
	"resume":      nil,
	"rerun":       nil,
	"recover":     nil,
	"abandon":     nil,
	"delete":      nil,
	"criteria":    nil,
	"approve":     nil,
	"answer":      nil,
	"step":        {"complete"},
	"check":       nil,
	"task":        nil,
	"exec":        nil,
	"device":      {"ios", "android"},
	"handoff":     {"validate"},
	"plan":        {"check"},
	"secret-scan": nil,
	"setup":       nil,
	"ci":          {"status", "variable"},
	"guard":       {"greenfield"},
	"onboarding":  {"verify-approval", "check-citations"},
	"audit-tests": {"rank", "merge", "render", "time", "publish"},
	"internal":    {"drive", "turn-committed", "statusline-record", "watchdog", "ask-hook", "permission-host", "socket-probe"},
}

// checkSubcommand refuses a command whose first argument, --json aside, is
// not one of the subcommands the table gives it. A command with no
// arguments is left to its own usage.
func checkSubcommand(cmd string, args []string) error {
	subs := commands[cmd]
	if subs == nil {
		return nil
	}
	for _, s := range args {
		if s == "--json" {
			continue
		}
		if !slices.Contains(subs, s) {
			return errf(KindInvalidInput, "%s has no subcommand %q: it takes %s", cmd, s, strings.Join(subs, ", "))
		}
		return nil
	}
	return nil
}

// isCommand reports whether argv, the arguments after the binary, starts
// with a command of the table and, for a command that takes subcommands, one
// of them.
func isCommand(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	subs, ok := commands[argv[0]]
	switch {
	case !ok:
		return false
	case subs == nil:
		return true
	}
	return len(argv) > 1 && slices.Contains(subs, argv[1])
}

// action is something a view model allows now: the CLI command that does it,
// as its arguments after the binary and without --json. The extension runs
// exactly this argv, adding a value for each name in Params, and disables
// every action a view model doesn't list.
type action struct {
	ID   string   `json:"id"`
	Argv []string `json:"argv"`
	// Params are the values the operator gives before the command runs:
	// each workflow parameter of a run action, as <name>=<value>, and each
	// change a resume may make (J5.3), as --<name>=<value>.
	Params []actionParam `json:"params,omitempty"`
}

// actionParam is one value an action asks for.
type actionParam struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Default  string `json:"default,omitempty"`
	// Choices are the values it takes, when they are known.
	Choices []string `json:"choices,omitempty"`
	// Pick is the picker that lists its values, each by its number:
	// `prodcaptain pick <pick>`.
	Pick string `json:"pick,omitempty"`
	// Format is "number" for a value that must be a whole number, and
	// formatText for a long value of several lines, which also takes a file
	// (#189); Hint is what a field with another value says to type.
	Format string `json:"format,omitempty"`
	Hint   string `json:"hint,omitempty"`
	// Help is a line under the field, which says what to give.
	Help string `json:"help,omitempty"`
}

// runActions are the actions a run's status allows (runs.Info.Actions), each
// as its command on the run. Approve is bound to the manifest sha256 the
// contracts gate shows, so it approves only what the operator saw; answer
// asks for the answer, which goes after --.
func runActions(info runs.Info) []action {
	out := make([]action, 0, len(info.Actions))
	for _, a := range info.Actions {
		act := action{ID: a, Argv: []string{a, info.ID}}
		switch a {
		case runs.ActionApprove:
			if sum := gateSHA256(info.Park); sum != "" {
				act.Argv = append(act.Argv, "--sha256", sum)
			}
		case runs.ActionAnswer:
			act.Params = []actionParam{{Name: "answer", Required: true}}
		case runs.ActionFixHandoff:
			act.Argv = []string{runs.ActionResume, info.ID, "--fix-handoff"}
		case runs.ActionRemoveStale:
			// The operator confirms it first (J5.10).
			act.Argv = []string{runs.ActionRecover, info.ID, "--remove-stale"}
		}
		out = append(out, act)
	}
	return out
}

// gateSHA256 is the manifest sha256 the contracts gate a run parked at
// shows, or "" for any other park.
func gateSHA256(p *model.Park) string {
	if p == nil || p.Kind != model.ParkApproval {
		return ""
	}
	data, _ := p.Data.(map[string]any)
	sum, _ := data["manifest_sha256"].(string)
	return sum
}

// terminal is a terminal the extension opens for a command that needs one,
// such as a sign-in (ADR-006): it runs ShellPath with ShellArgs in Cwd, with
// Env added to the extension's environment, as VS Code's TerminalOptions
// take them. It is always this binary running one of its own commands, which
// prepares the rest of its environment itself.
type terminal struct {
	Name      string            `json:"name"`
	ShellPath string            `json:"shellPath"`
	ShellArgs []string          `json:"shellArgs"`
	Cwd       string            `json:"cwd"`
	Env       map[string]string `json:"env"`
}

// terminalResult is the result of a command that answers with a terminal to
// open instead of running.
type terminalResult struct {
	Terminal terminal `json:"terminal"`
}

// terminal is the spec of a terminal that runs this binary with args, in
// cwd. A ProdCaptain home set by PRODCAPTAIN_HOME is passed on, so the command in
// the terminal reads the same home as this one.
func (a *app) terminal(name, cwd string, args ...string) (terminalResult, error) {
	exe, err := a.executable()
	if err != nil {
		return terminalResult{}, err
	}
	env := map[string]string{}
	if h := a.env.getenv("PRODCAPTAIN_HOME"); h != "" {
		env["PRODCAPTAIN_HOME"] = h
	}
	return terminalResult{Terminal: terminal{Name: name, ShellPath: exe, ShellArgs: args, Cwd: cwd, Env: env}}, nil
}

// cwd is the command's working directory, as an absolute path.
func (a *app) cwd() (string, error) {
	if a.env.dir != "" {
		return filepath.Abs(a.env.dir)
	}
	return os.Getwd()
}

// executable is this binary's path, as a terminal spec runs it.
func (a *app) executable() (string, error) {
	if a.env.executable != "" {
		return a.env.executable, nil
	}
	return os.Executable()
}
