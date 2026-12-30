package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"prodcaptain/internal/profile"
)

// Coverage (#349; J1.7): the project's tests, CI and setup docs are compared
// with its checks, and what no check covers is shown as a check to confirm
// once, with its command, runner, services, setup tasks, seed data, devices
// and network need. It reads files only and runs nothing. Nothing is added to
// the profile until the operator confirms it.

// ProposedCheck is a check the project's own files suggest.
type ProposedCheck struct {
	ID       string   `json:"id"`
	Command  string   `json:"command"`
	Runner   string   `json:"runner"`
	Services []string `json:"services"`
	// Setup are the profile's tasks that look like this suite's setup, such
	// as a database reset.
	Setup []string `json:"setup"`
	// Seed are the project's own seed or migration commands of the suite.
	Seed    []string `json:"seed"`
	Devices []string `json:"devices"`
	Network bool     `json:"network"`
	// Source is where it was found, and Why what no check covers.
	Source string `json:"source"`
	Why    string `json:"why"`
}

// testCommand matches the commands that run a project's tests.
var testCommand = regexp.MustCompile(`(?i)\b(go test|npm (run )?test\S*|npm t\b|yarn (run )?test\S*|pnpm (run )?test\S*|pytest|python3? -m pytest|make test\S*|cargo test|\./?gradlew\s+\S*test\S*|gradle\s+\S*test\S*|mvn\s+(-\S+\s+)*(verify|test)|xcodebuild\b.*\btest\b|flutter test|bundle exec rspec|dotnet test|tox\b)`)

// seedCommand matches the commands that migrate or seed a database.
var seedCommand = regexp.MustCompile(`(?i)\b(seed|migrate|db:reset|db:setup|db:migrate|prisma (migrate|db)|alembic|flyway|liquibase|psql\b.*\.sql)`)

// serviceNames are the images and names that mean a service a suite needs.
var serviceNames = []string{"postgres", "mysql", "mariadb", "mongo", "redis", "rabbitmq", "kafka", "elasticsearch", "localstack", "minio"}

var (
	downloadCommand = regexp.MustCompile(`(?i)\b(npm (ci|install)|yarn install|pnpm install|pip3? install|go mod download|pod install|gradlew|gradle\b|mvn\b|bundle install|cargo fetch|flutter pub get)`)
	iosCommand      = regexp.MustCompile(`(?i)xcodebuild\b.*(simulator|-destination)|xcodebuild\b.*\btest\b`)
	androidCommand  = regexp.MustCompile(`(?i)connected(Debug)?(AndroidTest|Check)|androidTest.*emulator`)
)

type found struct {
	command  string
	source   string
	services []string
	seed     []string
}

// Uncovered are the checks the project's own files suggest that none of its
// checks covers. A suite that needs a service, such as a database, is covered
// only by a runtime check, one with setup tasks or one the operator already
// confirmed with services, even when a check with the same command exists.
func Uncovered(worktree string, have []profile.Check, tasks []profile.Task) []ProposedCheck {
	var out []ProposedCheck
	used := map[string]bool{}
	for _, f := range discover(worktree) {
		keys := commandKeys(f.command)
		if len(keys) == 0 {
			continue
		}
		covered, sameCommand := false, false
		for _, h := range have {
			if h.NotApplicableReason != nil || !sharesKey(keys, commandKeys(h.Command)) {
				continue
			}
			sameCommand = true
			if len(f.services) == 0 || h.Runtime || len(h.Setup) > 0 || len(h.Services) > 0 {
				covered = true
			}
		}
		if covered {
			continue
		}
		p := ProposedCheck{
			Command: f.command, Runner: strings.Fields(keys[0])[0], Services: nonNil(f.services), Seed: nonNil(f.seed), Source: f.source,
			Setup: []string{}, Devices: []string{},
		}
		p.Network = downloadCommand.MatchString(f.command)
		if iosCommand.MatchString(f.command) {
			p.Devices = append(p.Devices, profile.PlatformIOS)
		}
		if androidCommand.MatchString(f.command) {
			p.Devices = append(p.Devices, profile.PlatformAndroid)
		}
		if len(f.services) > 0 {
			for _, t := range tasks {
				if seedCommand.MatchString(t.Command) {
					p.Setup = append(p.Setup, t.ID)
				}
			}
		}
		switch {
		case sameCommand:
			p.Why = "a check runs this command, but not with the " + strings.Join(f.services, ", ") + " it needs: no check has a runtime, setup tasks or services for it"
		case len(f.services) > 0:
			p.Why = "no check runs this suite, which needs " + strings.Join(f.services, ", ")
		default:
			p.Why = "no check runs this command"
		}
		p.ID = proposedID(f, keys, used)
		out = append(out, p)
	}
	if out == nil {
		out = []ProposedCheck{}
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

var nonID = regexp.MustCompile(`[^a-z0-9]+`)

// proposedID is a unique ID for a proposed check, from its command.
func proposedID(f found, keys []string, used map[string]bool) string {
	id := strings.Trim(nonID.ReplaceAllString(strings.ToLower(keys[0]), "-"), "-")
	if len(f.services) > 0 {
		id += "-" + strings.Trim(nonID.ReplaceAllString(strings.ToLower(f.services[0]), "-"), "-")
	}
	if id == "" {
		id = "tests"
	}
	base := id
	for n := 2; used[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	used[id] = true
	return id
}

func sharesKey(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// commandKeys are the keys of a command line's segments that run tests: the
// tool and what it runs, without its flags or variables, so `go test -json
// ./...` and `go test ./...` are the same key.
func commandKeys(cmd string) []string {
	var keys []string
	for _, seg := range regexp.MustCompile(`&&|;|\|\|`).Split(cmd, -1) {
		if !testCommand.MatchString(seg) {
			continue
		}
		var words []string
		for _, w := range strings.Fields(seg) {
			if strings.HasPrefix(w, "-") || strings.Contains(w, "=") || strings.HasPrefix(w, "$") {
				continue
			}
			words = append(words, w)
		}
		if len(words) == 0 {
			continue
		}
		switch words[0] {
		case "npm", "yarn", "pnpm":
			rest := words[1:]
			if len(rest) > 0 && rest[0] == "run" {
				rest = rest[1:]
			}
			script := "test"
			for _, w := range rest {
				if strings.HasPrefix(w, "test") || w == "t" {
					script = w
					break
				}
			}
			keys = append(keys, words[0]+" "+script)
		case "./gradlew", "gradlew", "gradle":
			keys = append(keys, "gradle "+strings.Join(words[1:], " "))
		default:
			if len(words) > 1 {
				keys = append(keys, words[0]+" "+words[1])
			} else {
				keys = append(keys, words[0])
			}
		}
	}
	return keys
}

// discover lists the test commands of the project's CI, package scripts,
// Makefile and setup docs.
func discover(worktree string) []found {
	var out []found
	out = append(out, ciCommands(worktree)...)
	out = append(out, packageScripts(worktree)...)
	out = append(out, makeTargets(worktree)...)
	out = append(out, docCommands(worktree)...)
	// The same command from several places is one: the first source stays.
	seen := map[string]bool{}
	var uniq []found
	for _, f := range out {
		k := strings.Join(commandKeys(f.command), "|") + "|" + strings.Join(f.services, ",")
		if seen[k] {
			continue
		}
		seen[k] = true
		uniq = append(uniq, f)
	}
	return uniq
}

func readRel(worktree, rel string) string {
	data, err := os.ReadFile(filepath.Join(worktree, rel)) // #nosec G304 -- the project's own file
	if err != nil {
		return ""
	}
	return string(data)
}

var indentOf = regexp.MustCompile(`^( *)`)

// ciCommands reads GitHub Actions workflows: each job's test commands, with
// the services and seed commands of the same job.
func ciCommands(worktree string) []found {
	files, _ := filepath.Glob(filepath.Join(worktree, ".github", "workflows", "*.y*ml"))
	sort.Strings(files)
	var out []found
	for _, file := range files {
		rel, _ := filepath.Rel(worktree, file)
		var jobs []*ciJob
		var cur *ciJob
		inServices, servicesIndent, runIndent := false, 0, -1
		inJobs := false
		for _, line := range strings.Split(readRel(worktree, rel), "\n") {
			trim := strings.TrimSpace(line)
			ind := len(indentOf.FindString(line))
			if trim == "" || strings.HasPrefix(trim, "#") {
				continue
			}
			if ind == 0 {
				inJobs = trim == "jobs:"
				continue
			}
			if !inJobs {
				continue
			}
			if ind == 2 && strings.HasSuffix(trim, ":") {
				cur = &ciJob{}
				jobs = append(jobs, cur)
				inServices, runIndent = false, -1
				continue
			}
			if cur == nil {
				continue
			}
			if runIndent >= 0 {
				if ind > runIndent {
					addCommand(cur, trim)
					continue
				}
				runIndent = -1
			}
			if inServices {
				if ind <= servicesIndent {
					inServices = false
				} else if ind == servicesIndent+2 && strings.HasSuffix(trim, ":") {
					cur.services = append(cur.services, strings.TrimSuffix(trim, ":"))
					continue
				} else if strings.HasPrefix(trim, "image:") {
					for _, n := range serviceNames {
						if strings.Contains(strings.ToLower(trim), n) && len(cur.services) > 0 {
							cur.services[len(cur.services)-1] = n
						}
					}
					continue
				}
			}
			if trim == "services:" {
				inServices, servicesIndent = true, ind
				continue
			}
			t := strings.TrimPrefix(trim, "- ")
			if rest, ok := strings.CutPrefix(t, "run:"); ok {
				rest = strings.TrimSpace(rest)
				if rest == "|" || rest == ">" || rest == "|-" || rest == ">-" {
					runIndent = ind
					if strings.HasPrefix(trim, "- ") {
						runIndent = ind + 2
					}
					continue
				}
				addCommand(cur, strings.Trim(rest, `"'`))
			}
		}
		for _, j := range jobs {
			for _, c := range j.cmds {
				out = append(out, found{command: c, source: rel, services: j.services, seed: j.seed})
			}
		}
	}
	return out
}

// addCommand sorts a CI command into the job's test or seed commands.
type ciJob struct{ cmds, seed, services []string }

func addCommand(j *ciJob, line string) {
	switch {
	case testCommand.MatchString(line):
		j.cmds = append(j.cmds, line)
	case seedCommand.MatchString(line):
		j.seed = append(j.seed, line)
	}
}

// packageScripts reads package.json's test scripts.
func packageScripts(worktree string) []found {
	var out []found
	for _, rel := range []string{"package.json"} {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal([]byte(readRel(worktree, rel)), &pkg) != nil {
			continue
		}
		names := make([]string, 0, len(pkg.Scripts))
		for n := range pkg.Scripts {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if !strings.HasPrefix(n, "test") {
				continue
			}
			cmd := "npm run " + n
			if n == "test" {
				cmd = "npm test"
			}
			f := found{command: cmd, source: rel + " (script " + n + ")"}
			if low := strings.ToLower(n + " " + pkg.Scripts[n]); strings.Contains(low, "db") || strings.Contains(low, "database") || strings.Contains(low, "integration") {
				for _, s := range serviceNames {
					if strings.Contains(low, s) {
						f.services = append(f.services, s)
					}
				}
			}
			out = append(out, f)
		}
	}
	return out
}

var makeTarget = regexp.MustCompile(`(?m)^(test[A-Za-z0-9_.-]*):`)

// makeTargets reads the Makefile's test targets.
func makeTargets(worktree string) []found {
	var out []found
	for _, m := range makeTarget.FindAllStringSubmatch(readRel(worktree, "Makefile"), -1) {
		out = append(out, found{command: "make " + m[1], source: "Makefile (target " + m[1] + ")"})
	}
	return out
}

var backticked = regexp.MustCompile("`([^`\n]+)`")

// docCommands reads the setup docs' test commands.
func docCommands(worktree string) []found {
	var out []found
	for _, rel := range []string{"README.md", "CONTRIBUTING.md", "docs/development.md"} {
		for _, m := range backticked.FindAllStringSubmatch(readRel(worktree, rel), -1) {
			if testCommand.MatchString(m[1]) {
				out = append(out, found{command: strings.TrimSpace(m[1]), source: rel})
			}
		}
	}
	return out
}

// ErrNoProposal is a confirmation of a check the last diagnosis didn't offer.
var ErrNoProposal = errors.New("the last diagnosis offered no such check")

// ProposalByID is the proposed check id of the project's last diagnosis.
func ProposalByID(home, project, id string) (ProposedCheck, error) {
	d, err := ReadDiagnosis(home, project)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ProposedCheck{}, err
	}
	if d != nil {
		for _, p := range d.Uncovered {
			if strings.EqualFold(p.ID, id) {
				return p, nil
			}
		}
	}
	return ProposedCheck{}, fmt.Errorf("%w: run `prodcaptain setup --diagnose` to list what no check covers", ErrNoProposal)
}
