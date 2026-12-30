package checks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/gotest"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// session is the run's session of its project's VM (ADR-024), for profile p,
// whose runtime is rt, and the run in runDir on worktree. Only a profile
// that allows runtime has one (J1.8).
func (r Runner) session(home string, p *profile.Profile, rt *profile.Runtime, runDir, worktree string) (*lima.Session, error) {
	if rt == nil {
		return nil, &lima.Refusal{Reason: "the profile " + p.Path + " has no runtime", Next: "the operator sets one with prodcaptain profile runtime lima"}
	}
	perm, err := p.Permissions()
	if err != nil {
		return nil, err
	}
	if !perm.Allows(profile.UseRuntime) {
		return nil, NeedsPermission(profile.UseRuntime, "this needs the project's VM")
	}
	vm, err := lima.New(home, p.ID, r.getenv)
	if err != nil {
		return nil, &lima.Refusal{Reason: err.Error(), Next: lima.InstallFix}
	}
	return lima.Open(runDir, worktree, r.getenv("HOME"), vm, *rt), nil
}

// exitRan is how a command that ended with exit after duration ran, as a
// check's record says it: what its timeout, timeoutS, says of 124 in the VM.
func exitRan(exit int, duration time.Duration, timeoutS int, outPath string, inVM bool) ran {
	ms := duration.Milliseconds()
	code := exit
	res := ran{status: StatusFail, exit: &code, duration: &ms}
	switch {
	case exit == 0:
		res.status = StatusPass
	case inVM && exit == lima.ExitTimedOut:
		res.next = fmt.Sprintf("the command ran past its timeout_s of %d s: make it faster, or raise timeout_s in the profile", timeoutS)
	default:
		res.next = "read the output in " + outPath + " and fix what it reports"
	}
	return res
}

// runInVM runs command in the run's VM, with its output to w.
func runInVM(ctx context.Context, s *lima.Session, command string, timeoutS int, w io.Writer, outPath string) (ran, error) {
	start := time.Now()
	exit, err := s.Run(ctx, command, time.Duration(timeoutS)*time.Second, w)
	if err != nil {
		return ran{}, err
	}
	return exitRan(exit, time.Since(start), timeoutS, outPath, true), nil
}

// taskRunner runs a run's tasks, for certification and for the check
// service: in the VM for a runtime task, else under the seatbelt.
type taskRunner struct {
	r        Runner
	home     string
	project  *profile.Profile
	runDir   string
	worktree string
	// agent says the task runs for an agent: under the seatbelt it can't read
	// git metadata.
	agent bool
	// vm opens the run's VM session when a task first needs it.
	vm func() (*lima.Session, error)
}

// run runs task t, with its output to w, and returns how it ran. A service
// task is started and left running; it ran when it started.
func (tr taskRunner) run(ctx context.Context, t profile.Task, w io.Writer, outPath string) (ran, error) {
	if t.Runtime {
		s, err := tr.vm()
		if err != nil {
			return ran{}, err
		}
		if t.Service {
			start := time.Now()
			exit, err := s.StartService(ctx, t.ID, t.Command, w)
			if err != nil {
				return ran{}, err
			}
			res := exitRan(exit, time.Since(start), t.TimeoutS, outPath, true)
			if res.status == StatusPass {
				fmt.Fprintf(w, "prodcaptain: the service %s runs; read its log with prodcaptain exec -- journalctl --user -u %s\n", t.ID, lima.ServiceUnit(t.ID))
			}
			return res, nil
		}
		return runInVM(ctx, s, t.Command, t.TimeoutS, w, outPath)
	}
	c := profile.Check{ID: t.ID, Command: t.Command, TimeoutS: t.TimeoutS}
	spec, err := tr.r.specFor(ctx, tr.home, tr.project.ID, tr.worktree, c, tr.agent)
	if err != nil {
		return ran{}, err
	}
	return tr.r.runTo(ctx, spec, c, w, outPath)
}

// setup runs the setup tasks of check c, in order, before certification
// runs it, with their output to w: the check then starts from clean service
// state, whatever an agent did with the services. A task that fails stops
// the rest; the check is then a failure, never a pass.
func (tr taskRunner) setup(ctx context.Context, c profile.Check, tasks []profile.Task, w io.Writer, outPath string) (ran, bool, error) {
	for _, id := range c.Setup {
		t, err := profile.TaskByID(tasks, id)
		if err != nil {
			return ran{}, false, err
		}
		fmt.Fprintf(w, "prodcaptain: setup task %s: %s\n", t.ID, t.Command)
		got, err := tr.run(ctx, t, w, outPath)
		if err != nil {
			return ran{}, false, err
		}
		if got.status != StatusPass {
			got.status = StatusFail
			got.setupTask = t.ID
			got.next = setupTaskFailed(t.ID, c.ID) + ": read " + outPath + " and fix it"
			return got, false, nil
		}
	}
	return ran{}, true, nil
}

// setupTaskFailed says that setup task task of check check failed, so the
// check did not run.
func setupTaskFailed(task, check string) string {
	return fmt.Sprintf("the setup task %s of check %s failed, so the check did not run", task, check)
}

// certifyOne runs check c for certification, with its output in outPath:
// its setup tasks first, then the check, in the VM for a runtime check, else
// under the seatbelt of spec. For a runtime check, the VM's copy of the
// worktree first loses what commands wrote there, so the setup tasks and the
// check run on the candidate tree alone. An error that isRefusal names is a
// check that can't run.
func (r Runner) certifyOne(ctx context.Context, tr taskRunner, c profile.Check, tasks []profile.Task, spec sandbox.Spec, outPath string) (ran, error) {
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- the run's own folder
	if err != nil {
		return ran{}, err
	}
	// Through a pipe, never the file itself, as runOne does.
	w := io.Writer(struct{ io.Writer }{f})
	if c.Runtime {
		var s *lima.Session
		if s, err = tr.vm(); err == nil {
			err = s.Clean(ctx, w)
		}
	}
	var got ran
	ok := false
	if err == nil {
		got, ok, err = tr.setup(ctx, c, tasks, w, outPath)
	}
	if err == nil && ok && len(c.Devices) > 0 {
		// A mobile check reaches the services its setup started on the
		// Mac's 127.0.0.1.
		var env []string
		if env, err = forwardServices(ctx, tr, tasks, w); err == nil {
			spec.Env = append(slices.Clone(spec.Env), env...)
		}
	}
	if err == nil && ok {
		// Only the check's own output is read for its skipped tests, never
		// its setup tasks'.
		cw, stream := skipsWriter(c, w)
		if c.Runtime {
			var s *lima.Session
			if s, err = tr.vm(); err == nil {
				got, err = runInVM(ctx, s, c.Command, c.TimeoutS, cw, outPath)
			}
		} else {
			var outputStart int64
			if outputStart, err = f.Seek(0, io.SeekCurrent); err == nil {
				got, err = r.runTo(ctx, spec, c, cw, outPath)
				if got.next == NetworkHint {
					// Only the check's own output can justify granting it network access.
					got.networkDenied = slices.ContainsFunc(strings.Split(strings.ToLower(tailFrom(outPath, outputStart)), "\n"), networkRefused)
				}
			}
		}
		if stream != nil && err == nil {
			err = stream.Flush()
		}
		skips := gotest.Of(c.Skips, stream)
		got.skips = &skips
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return got, err
}

// skipsWriter is where check c writes its output: w, through a reader of
// its format that shows the tests' output as text when it names one (#289).
func skipsWriter(c profile.Check, w io.Writer) (io.Writer, *gotest.Stream) {
	if c.Skips != gotest.Format {
		return w, nil
	}
	s := &gotest.Stream{Text: w}
	return s, s
}

// skippedFile is the record of check id's skipped tests on a tree, beside
// its result.
func skippedFile(dir, id string) string { return filepath.Join(dir, id+".skipped.json") }

// writeSkipped records skips as check id's skipped tests in dir.
func writeSkipped(dir, id string, skips gotest.Skips) error {
	data, err := json.MarshalIndent(skips, "", "  ")
	if err != nil {
		return err
	}
	return writeJSON(skippedFile(dir, id), append(data, '\n'))
}

// readSkipped reads check id's skipped tests in dir: unknown when they
// have no readable record.
func readSkipped(dir, id string) gotest.Skips {
	data, err := os.ReadFile(skippedFile(dir, id)) // #nosec G304 -- the run's own folder
	if err != nil {
		return gotest.Unknown(gotest.NotRecord)
	}
	var s gotest.Skips
	if json.Unmarshal(data, &s) != nil || (!s.Known && s.Reason == "") {
		return gotest.Unknown(gotest.NotRecord)
	}
	if s.Tests == nil {
		s.Tests = []string{}
	}
	return s
}

// Artifact is one file a check left as evidence: its path in the run
// folder, and its sha256.
type Artifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// artifactsFile is the record of check id's artifacts on a tree, beside its
// result.
func artifactsFile(dir, id string) string { return filepath.Join(dir, id+".artifacts.json") }

// collectArtifacts copies check c's artifacts into dir/<id>/, from the VM's
// copy of the worktree for a runtime check, else from the worktree, and
// records each file's path in the run folder and its sha256 beside the
// check's result. A missing artifact is left out.
func collectArtifacts(ctx context.Context, runDir, dir, worktree string, c profile.Check, s *lima.Session, log io.Writer) ([]Artifact, error) {
	dest := filepath.Join(dir, c.ID)
	if err := os.RemoveAll(dest); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return nil, err
	}
	var files []string
	var err error
	if c.Runtime {
		files, err = s.CopyOut(ctx, c.Artifacts, dest, log)
	} else {
		files, err = copyArtifacts(worktree, c.Artifacts, dest)
	}
	if err != nil {
		return nil, fmt.Errorf("copy the artifacts of check %s: %w", c.ID, err)
	}
	out := []Artifact{}
	for _, f := range files {
		path := filepath.Join(dest, filepath.FromSlash(f))
		sum, err := fileSHA256(path)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(runDir, path)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: filepath.ToSlash(rel), SHA256: sum})
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return out, writeJSON(artifactsFile(dir, c.ID), append(data, '\n'))
}

// copyArtifacts copies the regular files of paths, files or folders under
// worktree, into dest, keeping their relative paths. A link inside a folder
// is never followed; a path whose folders or itself lead out of the worktree
// through a link is refused, and nothing of it is copied.
func copyArtifacts(worktree string, paths []string, dest string) ([]string, error) {
	// The worktree's own path may go through a link, as /tmp does.
	base, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range paths {
		root, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(p)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if rel, err := filepath.Rel(base, root); err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("the artifact %q leads out of the worktree through a link, so it is not copied", p)
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			rel, err := filepath.Rel(base, path)
			if err != nil || !filepath.IsLocal(rel) {
				return err
			}
			if err := copyFile(path, filepath.Join(dest, rel)); err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func copyFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	in, err := os.Open(from) // #nosec G304 -- an artifact the profile names, in the worktree
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- the run's own folder
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- the run's own folder
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// readArtifacts reads the artifacts recorded for check id in dir; none when
// it has no record.
func readArtifacts(dir, id string) []Artifact {
	data, err := os.ReadFile(artifactsFile(dir, id)) // #nosec G304 -- the run's own folder
	if err != nil {
		return nil
	}
	var out []Artifact
	if json.Unmarshal(data, &out) != nil {
		return nil
	}
	return out
}

// isRefusal reports whether err is a runtime that can't be used: the check
// can't run, which is never its failure nor its pass.
func isRefusal(err error) (*lima.Refusal, bool) {
	var r *lima.Refusal
	if errors.As(err, &r) {
		return r, true
	}
	if errors.Is(err, ErrSandboxUnavailable) {
		return &lima.Refusal{Reason: err.Error(), Next: sandbox.UnavailableFix}, true
	}
	return nil, false
}

// shellJoin is argv as one bash command line, each word quoted.
func shellJoin(argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = lima.Quote(a)
	}
	return strings.Join(words, " ")
}
