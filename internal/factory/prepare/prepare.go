// Package prepare works out what a project's checks need that git doesn't
// hold, from the repository's lockfiles, toolchain files, CI and docs (#348;
// #332). It reads files only and runs nothing: the run executes the plan in
// the check sandbox, within the project's permissions. The commands are the
// project's own documented ones, never a script of ProdCaptain's, and no
// secret value is read into a message, a plan or a log.
package prepare

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Need is a tool the checks need, with the version the repository names.
type Need struct {
	Tool    string `json:"tool"`
	Version string `json:"version,omitempty"`
	Source  string `json:"source"`
	// Binary is the command that must be on PATH; empty when a step meets
	// the Need, as Gradle's wrapper does.
	Binary string `json:"-"`
}

// Step is one command of the preparation.
type Step struct {
	ID      string
	Command string
	// Download says the command fetches from the network: it needs the
	// project's downloads permission.
	Download bool
	// Inputs are the files, relative to the worktree, whose content decides
	// whether the step is still current.
	Inputs []string
	// Produces is a path, relative to the worktree, that the step leaves; a
	// step whose result is gone runs again.
	Produces string
}

// Plan is what a worktree's preparation holds.
type Plan struct {
	Needs []Need
	Steps []Step
	// Requirements are what only the operator can provide, each one plain
	// sentence.
	Requirements []string
	// Created are files the plan wrote in the worktree, by path.
	Created []string
}

// Options is what Detect reads beyond the files.
type Options struct {
	// LookPath finds a tool on PATH; nil is exec.LookPath.
	LookPath func(string) (string, error)
	// Ignored reports whether git ignores a path of the worktree; nil
	// means nothing is ignored, so no file is written.
	Ignored func(rel string) bool
}

// Detect works out the plan for the worktree, and writes the local
// environment file when the repository documents one. A tool that isn't on
// PATH is an outstanding requirement: ProdCaptain installs none (Lima,
// Xcode, the Android SDK, gh and git included).
func Detect(worktree string, o Options) (Plan, error) {
	if o.LookPath == nil {
		o.LookPath = exec.LookPath
	}
	var p Plan
	dirs, err := projectDirs(worktree)
	if err != nil {
		return p, err
	}
	have := func(rel string) bool {
		_, err := os.Stat(filepath.Join(worktree, rel))
		return err == nil
	}
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(worktree, rel)) // #nosec G304 -- the project's own file
		if err != nil {
			return ""
		}
		return string(b)
	}
	join := func(dir, name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
	prefix := func(dir string) string {
		if dir == "." {
			return ""
		}
		return "cd " + dir + " && "
	}
	// add plans a step that generates files in the worktree only when git
	// ignores each of them: a commit never carries what preparation made.
	// Each is a folder, and git matches a pattern such as node_modules/ to
	// one that doesn't exist yet only by a path that ends in a slash.
	add := func(s Step, generated ...string) {
		for _, g := range generated {
			if o.Ignored == nil || !o.Ignored(g) && (have(g) || !o.Ignored(g+"/")) {
				p.Requirements = append(p.Requirements, "Run `"+s.Command+"` yourself: git doesn't ignore "+g+", so ProdCaptain doesn't generate it where a commit could carry it.")
				return
			}
		}
		p.Steps = append(p.Steps, s)
	}
	for _, d := range dirs {
		if have(join(d, "go.mod")) {
			ver := firstMatch(read(join(d, "go.mod")), `(?m)^go\s+(\S+)`)
			p.Needs = append(p.Needs, Need{Tool: "go", Version: ver, Source: join(d, "go.mod"), Binary: "go"})
			p.Steps = append(p.Steps, Step{
				ID: "go-mod-" + slug(d), Command: prefix(d) + "go mod download", Download: true,
				Inputs: nonEmpty(have, join(d, "go.mod"), join(d, "go.sum")),
			})
		}
		if have(join(d, "package.json")) {
			p.Needs = append(p.Needs, Need{
				Tool: "node", Version: nodeVersion(d, have, read, join), Source: nodeSource(d, have, join), Binary: "node",
			})
			if cmd, lock := nodeInstall(d, have, join); cmd != "" {
				add(Step{
					ID: "node-" + slug(d), Command: prefix(d) + cmd, Download: true,
					Inputs: []string{join(d, "package.json"), lock}, Produces: join(d, "node_modules"),
				}, join(d, "node_modules"))
			}
			if expoWithoutNative(read(join(d, "package.json")), have, d, join) {
				add(Step{
					ID: "native-projects-" + slug(d), Command: prefix(d) + "npx expo prebuild --no-install",
					Download: true, Inputs: nonEmpty(have, join(d, "package.json"), join(d, "app.json")),
					Produces: firstMissing(have, join(d, "ios"), join(d, "android")),
				}, join(d, "ios"), join(d, "android"))
			}
		}
		// Gradle's wrapper downloads its distribution on first use.
		if props := join(d, "gradle/wrapper/gradle-wrapper.properties"); have(props) {
			ver := firstMatch(read(props), `gradle-([0-9][0-9A-Za-z.\-]*?)-(?:bin|all)\.zip`)
			p.Needs = append(p.Needs,
				Need{Tool: "gradle", Version: ver, Source: props},
				Need{Tool: "java", Source: props, Binary: "java"})
			p.Steps = append(p.Steps, Step{
				ID: "gradle-" + slug(d), Command: prefix(d) + "./gradlew --version", Download: true,
				Inputs: []string{props},
			})
		}
		if have(join(d, "Podfile.lock")) {
			p.Needs = append(p.Needs, Need{Tool: "cocoapods", Source: join(d, "Podfile.lock"), Binary: "pod"})
			add(Step{
				ID: "pods-" + slug(d), Command: prefix(d) + "pod install", Download: true,
				Inputs: []string{join(d, "Podfile.lock")}, Produces: join(d, "Pods"),
			}, join(d, "Pods"))
		}
		switch {
		case have(join(d, "uv.lock")):
			p.Needs = append(p.Needs, pythonNeed(d, have, read, join, "uv.lock"), Need{Tool: "uv", Source: join(d, "uv.lock"), Binary: "uv"})
			add(Step{ID: "uv-" + slug(d), Command: prefix(d) + "uv sync --frozen", Download: true,
				Inputs: []string{join(d, "uv.lock")}, Produces: join(d, ".venv")}, join(d, ".venv"))
		case have(join(d, "poetry.lock")):
			p.Needs = append(p.Needs, pythonNeed(d, have, read, join, "poetry.lock"), Need{Tool: "poetry", Source: join(d, "poetry.lock"), Binary: "poetry"})
			p.Steps = append(p.Steps, Step{ID: "poetry-" + slug(d), Command: prefix(d) + "poetry install", Download: true,
				Inputs: []string{join(d, "poetry.lock")}})
		}
	}
	p.Needs = append(p.Needs, ciNeeds(worktree, p.Needs)...)
	p.Needs = append(p.Needs, docNeeds(p.Needs, read)...)
	if err := envFile(worktree, have, read, o, &p); err != nil {
		return p, err
	}
	seen := map[string]bool{}
	for _, n := range p.Needs {
		if n.Binary == "" || seen[n.Binary] {
			continue
		}
		seen[n.Binary] = true
		if _, err := o.LookPath(n.Binary); err != nil {
			p.Requirements = append(p.Requirements, missingTool(n))
		}
	}
	sort.Strings(p.Requirements)
	return p, nil
}

func missingTool(n Need) string {
	what := n.Tool
	if n.Version != "" {
		what += " " + n.Version
	}
	return "Install " + what + ", which " + n.Source + " names: " + n.Binary + " isn't on the PATH, and ProdCaptain doesn't install it."
}

// Fingerprint is the hash of a step's command, the plan's versions and its
// input files' content, which says whether a recorded run is still current.
func Fingerprint(worktree string, s Step, versions string) string {
	h := sha256.New()
	h.Write([]byte(s.Command + "\x00" + versions))
	for _, in := range s.Inputs {
		b, _ := os.ReadFile(filepath.Join(worktree, in)) // #nosec G304 -- the project's own file
		h.Write([]byte("\x00" + in + "\x00"))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Current reports whether the step's result is still in the worktree.
func Current(worktree string, s Step) bool {
	if s.Produces == "" {
		return true
	}
	_, err := os.Stat(filepath.Join(worktree, s.Produces))
	return err == nil
}

// Versions is the plan's tools and versions in one line: when it changes, a
// recorded step is no longer trusted.
func (p Plan) Versions() string {
	var parts []string
	for _, n := range p.Needs {
		parts = append(parts, n.Tool+"="+n.Version)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

var safeDir = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// projectDirs are the worktree's root, its folders one level down, and the
// native projects in those: an Expo app in app/ generates app/android.
func projectDirs(worktree string) ([]string, error) {
	dirs := []string{"."}
	entries, err := os.ReadDir(worktree)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || !safeDir.MatchString(n) || n == "node_modules" || n == "vendor" || n == "Pods" || n == "testdata" {
			continue
		}
		dirs = append(dirs, n)
		for _, native := range []string{"android", "ios"} {
			if info, err := os.Stat(filepath.Join(worktree, n, native)); err == nil && info.IsDir() {
				dirs = append(dirs, n+"/"+native)
			}
		}
	}
	return dirs, nil
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(dir string) string {
	if dir == "." {
		return "root"
	}
	return strings.Trim(slugRe.ReplaceAllString(strings.ToLower(dir), "-"), "-")
}

func firstMatch(s, pattern string) string {
	m := regexp.MustCompile(pattern).FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func nonEmpty(have func(string) bool, rels ...string) []string {
	var out []string
	for _, r := range rels {
		if have(r) {
			out = append(out, r)
		}
	}
	return out
}

func firstMissing(have func(string) bool, rels ...string) string {
	for _, r := range rels {
		if !have(r) {
			return r
		}
	}
	return ""
}

func nodeSource(d string, have func(string) bool, join func(string, string) string) string {
	for _, f := range []string{".nvmrc", ".node-version", ".tool-versions"} {
		if have(join(d, f)) {
			return join(d, f)
		}
	}
	return join(d, "package.json")
}

func nodeVersion(d string, have func(string) bool, read func(string) string, join func(string, string) string) string {
	for _, f := range []string{".nvmrc", ".node-version"} {
		if have(join(d, f)) {
			return strings.TrimPrefix(strings.TrimSpace(read(join(d, f))), "v")
		}
	}
	if have(join(d, ".tool-versions")) {
		if v := firstMatch(read(join(d, ".tool-versions")), `(?m)^nodejs\s+(\S+)`); v != "" {
			return v
		}
	}
	var pkg struct {
		Engines map[string]string `json:"engines"`
	}
	if json.Unmarshal([]byte(read(join(d, "package.json"))), &pkg) == nil {
		return pkg.Engines["node"]
	}
	return ""
}

// nodeInstall is the install command of the lockfile the folder holds, and
// the lockfile; none without one, as an install with no lockfile isn't
// reproducible.
func nodeInstall(d string, have func(string) bool, join func(string, string) string) (cmd, lock string) {
	switch {
	case have(join(d, "package-lock.json")):
		return "npm ci", join(d, "package-lock.json")
	case have(join(d, "pnpm-lock.yaml")):
		return "pnpm install --frozen-lockfile", join(d, "pnpm-lock.yaml")
	case have(join(d, "yarn.lock")):
		return "yarn install --frozen-lockfile", join(d, "yarn.lock")
	}
	return "", ""
}

// expoWithoutNative: an Expo project whose iOS or Android project is
// generated, not committed.
func expoWithoutNative(pkg string, have func(string) bool, d string, join func(string, string) string) bool {
	var p struct {
		Deps    map[string]string `json:"dependencies"`
		DevDeps map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal([]byte(pkg), &p) != nil {
		return false
	}
	_, a := p.Deps["expo"]
	_, b := p.DevDeps["expo"]
	return (a || b) && (!have(join(d, "ios")) || !have(join(d, "android")))
}

func pythonNeed(d string, have func(string) bool, read func(string) string, join func(string, string) string, lock string) Need {
	n := Need{Tool: "python", Source: join(d, lock), Binary: "python3"}
	if have(join(d, ".python-version")) {
		n.Version, n.Source = strings.TrimSpace(read(join(d, ".python-version"))), join(d, ".python-version")
	}
	return n
}

var ciVersion = regexp.MustCompile(`(?m)^\s*(go|node|java|python)-version:\s*['"]?([0-9][0-9A-Za-z.\-x]*)['"]?`)

// ciNeeds are the versions the CI workflows name for a tool the files above
// gave no version for.
func ciNeeds(worktree string, have []Need) []Need {
	files, _ := filepath.Glob(filepath.Join(worktree, ".github", "workflows", "*.y*ml"))
	var out []Need
	versioned := map[string]bool{}
	for _, n := range have {
		if n.Version != "" {
			versioned[n.Tool] = true
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f) // #nosec G304 -- the project's own file
		if err != nil {
			continue
		}
		rel, _ := filepath.Rel(worktree, f)
		for _, m := range ciVersion.FindAllStringSubmatch(string(b), -1) {
			if versioned[m[1]] {
				continue
			}
			versioned[m[1]] = true
			out = append(out, Need{Tool: m[1], Version: m[2], Source: filepath.ToSlash(rel)})
		}
	}
	return out
}

var docVersion = regexp.MustCompile(`(?i)\b(node(?:\.js)?|python|jdk|java)\s+v?([0-9]+(?:\.[0-9]+)*)\+?`)

// docNeeds are the versions README.md and CONTRIBUTING.md name for a tool
// nothing else gave a version for.
func docNeeds(have []Need, read func(string) string) []Need {
	versioned := map[string]bool{}
	for _, n := range have {
		if n.Version != "" {
			versioned[n.Tool] = true
		}
	}
	var out []Need
	for _, f := range []string{"README.md", "CONTRIBUTING.md"} {
		for _, m := range docVersion.FindAllStringSubmatch(read(f), -1) {
			tool := strings.ToLower(m[1])
			switch tool {
			case "node.js":
				tool = "node"
			case "jdk":
				tool = "java"
			}
			if versioned[tool] {
				continue
			}
			versioned[tool] = true
			out = append(out, Need{Tool: tool, Version: m[2], Source: f})
		}
	}
	return out
}

var envKey = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=(.*)$`)

func hasValue(raw string) bool {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), `"'`)) != ""
}

// envFile creates the local environment file from the example the repository
// documents, when git ignores it and it doesn't exist. The example's values
// are placeholders and are copied; a key whose example value is empty needs
// a value only the operator has: its name, never a value, is the
// requirement. An existing file is never changed, and only its key names
// are read.
func envFile(worktree string, have func(string) bool, read func(string) string, o Options, p *Plan) error {
	for _, ex := range []string{".env.example", ".env.sample", ".env.template"} {
		if !have(ex) {
			continue
		}
		var empty []string
		for _, line := range strings.Split(read(ex), "\n") {
			if m := envKey.FindStringSubmatch(line); m != nil && !hasValue(m[2]) {
				empty = append(empty, m[1])
			}
		}
		if have(".env") {
			held := map[string]bool{}
			for _, line := range strings.Split(read(".env"), "\n") {
				if m := envKey.FindStringSubmatch(line); m != nil && hasValue(m[2]) {
					held[m[1]] = true
				}
			}
			var left []string
			for _, k := range empty {
				if !held[k] {
					left = append(left, k)
				}
			}
			empty = left
		} else {
			if o.Ignored == nil || !o.Ignored(".env") {
				p.Requirements = append(p.Requirements, "Create .env from "+ex+" yourself: git doesn't ignore it, so ProdCaptain doesn't write it where a commit could carry its values.")
				return nil
			}
			f, err := os.OpenFile(filepath.Join(worktree, ".env"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the project's own file
			if err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			if err == nil {
				_, werr := f.WriteString(read(ex))
				if cerr := f.Close(); werr == nil {
					werr = cerr
				}
				if werr != nil {
					return werr
				}
				p.Created = append(p.Created, ".env")
			}
		}
		if len(empty) > 0 {
			sort.Strings(empty)
			it := "it"
			if len(empty) > 1 {
				it = "them"
			}
			p.Requirements = append(p.Requirements, "Give .env a value for "+strings.Join(empty, ", ")+": only you have "+it+", and "+ex+" leaves "+it+" empty.")
		}
		return nil
	}
	return nil
}
