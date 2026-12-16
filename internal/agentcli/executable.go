package agentcli

// executableVars are the variables that name the program to run in place of
// each agent CLI, so a test can stand in a stub (architecture, Pinned CLI
// versions).
var executableVars = map[string]string{"claude": "PRODCAPTAIN_CLAUDE", "codex": "PRODCAPTAIN_CODEX"}

// Executable is the program that runs the agent CLI called name: the one its
// override variable names, else name itself, found on PATH. The driver runs in
// the run folder and agents in the worktree, so an override is an absolute
// path.
func Executable(name string, getenv func(string) string) string {
	if v, ok := executableVars[name]; ok {
		if path := getenv(v); path != "" {
			return path
		}
	}
	return name
}
