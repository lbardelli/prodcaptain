package checks

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// The requests the check service runs (ADR-024).
const (
	KindCheck = "check"
	KindTask  = "task"
	KindExec  = "exec"
)

// ExecTimeout is how long one `prodcaptain exec` command may run.
const ExecTimeout = 30 * time.Minute

// RefusedFile records, one JSON line each, every request the check service
// refused, in the run's agent-checks folder.
const RefusedFile = "refused.jsonl"

// Service is a run's check service (ADR-024): the run's driver serves it on
// a Unix socket of its own, and the edit step that is running reaches it,
// with a token that ends with the step. It runs the step's `prodcaptain
// check <id>`, `task <id>` and `exec -- <command>` outside the agent's own
// sandbox, under the seatbelt or in the project's VM, and returns the output,
// as it comes, and the exit status. Its records go to the run's
// agent-checks/, and are never evidence. Claude and Codex use the same path,
// so the seatbelt never nests inside Codex's sandbox.
type Service struct {
	runID    string
	runDir   string
	worktree string
	home     string
	r        Runner
	// profile, when set, is the project's: a diagnosis's scratch run folder
	// has no run record to name it. Set before any grant.
	profile  *profile.Profile
	log      io.Writer
	cliPath  func(string) string
	socket   string
	listener net.Listener
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	mu     sync.Mutex
	active *grant
	// checks are the grants of the mobile checks that run now, by step: each
	// runs only device operations, on its own devices (ADR-025).
	checks map[string]*grant
	// codexProbe is the Codex socket probe's result, once it ran.
	codexProbed bool
	codexErr    error
	execs       int
	grants      int
	devices     int
}

// grant is one edit step's access to the service, or one mobile check's.
type grant struct {
	step   string
	token  string
	ctx    context.Context
	cancel context.CancelFunc
	// platforms, for a mobile check's grant, are its devices; nil for an
	// edit step, which may use every device of the profile's mobile checks.
	platforms []string
}

var (
	servicesMu sync.Mutex
	services   = map[string]*Service{}
)

// serviceFor is the check service of the run in runDir, served by this
// process; nil when there is none.
func serviceFor(runDir string) *Service {
	abs, err := filepath.Abs(runDir)
	if err != nil {
		return nil
	}
	servicesMu.Lock()
	defer servicesMu.Unlock()
	return services[abs]
}

// checkGrant gives mobile check c, which the run runs now for an agent or
// for certification, its own access to the service: a token that runs only
// device operations, on c's devices, until end. env are the variables the
// check's command gets.
func (s *Service) checkGrant(c profile.Check) (env []string, end func(), err error) {
	token, err := newToken()
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	s.grants++
	step := fmt.Sprintf("check:%s:%d", c.ID, s.grants)
	ctx, cancel := context.WithCancel(s.ctx)
	g := &grant{step: step, token: token, ctx: ctx, cancel: cancel, platforms: slices.Clone(c.Devices)}
	if s.checks == nil {
		s.checks = map[string]*grant{}
	}
	s.checks[step] = g
	s.mu.Unlock()
	end = func() {
		s.mu.Lock()
		delete(s.checks, step)
		s.mu.Unlock()
		cancel()
	}
	env = []string{model.EnvCheckSocket + "=" + s.socket, model.EnvCheckRun + "=" + s.runID,
		model.EnvCheckStep + "=" + step, model.EnvCheckToken + "=" + token}
	return env, end, nil
}

// serviceRequest is one request, a JSON line.
type serviceRequest struct {
	Run   string   `json:"run"`
	Step  string   `json:"step"`
	Token string   `json:"token"`
	Kind  string   `json:"kind"`
	ID    string   `json:"id,omitempty"`
	Argv  []string `json:"argv,omitempty"`
}

// Frame is one JSON line of the service's answer: output, as it comes, then
// one frame that is Done, or an Error.
type Frame struct {
	Output string `json:"output,omitempty"`
	Done   bool   `json:"done,omitempty"`
	Exit   *int   `json:"exit,omitempty"`
	Status string `json:"status,omitempty"`
	Record string `json:"record,omitempty"`
	Next   string `json:"next,omitempty"`
	Error  string `json:"error,omitempty"`
}

// socketRoot holds privateDir: /tmp, unless a test binary that acts as
// prodcaptain names another (UseSocketRoot).
var socketRoot = "/tmp"

// UseSocketRoot makes dir hold the check service's socket folder, in this
// process. Only a test binary calls it, before it starts, where its own
// sandbox lets it bind sockets only under its temporary folder; no input at
// run time can.
func UseSocketRoot(dir string) { socketRoot = dir }

// privateDir is the folder of the run's sockets, the user's own: as the
// control socket's, under /tmp, as a long TMPDIR would exceed the socket
// path limit. It is resolved, as Codex's permission profile needs it.
func privateDir() (string, error) {
	dir := filepath.Join(socketRoot, "prodcaptain-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.IsDir():
		return "", fmt.Errorf("%s is not a real folder; remove it and try again", dir)
	case !ok || int64(st.Uid) != int64(os.Getuid()):
		return "", fmt.Errorf("%s belongs to another user", dir)
	case info.Mode().Perm() != 0o700:
		return "", fmt.Errorf("%s has mode %04o, want 0700; remove it and try again", dir, info.Mode().Perm())
	}
	return filepath.EvalSymlinks(dir)
}

// StartService serves the check service of the run in runDir, on worktree,
// until Close. log is the driver's log; cliPath gives the executable of an
// agent CLI the run recorded, for the Codex probe.
func StartService(runDir, worktree string, r Runner, log io.Writer, cliPath func(string) string) (*Service, error) {
	home, err := r.home()
	if err != nil {
		return nil, err
	}
	dir, err := privateDir()
	if err != nil {
		return nil, fmt.Errorf("the check service's folder: %w", err)
	}
	abs, err := filepath.Abs(runDir)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(abs))
	socket := filepath.Join(dir, hex.EncodeToString(sum[:12])+".check.sock")
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove a stale check service socket: %w", err)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, fmt.Errorf("serve the check service: %w", err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = l.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{runID: filepath.Base(abs), runDir: abs, worktree: worktree, home: home, r: r, log: log, cliPath: cliPath,
		socket: socket, listener: l, ctx: ctx, cancel: cancel}
	servicesMu.Lock()
	services[abs] = s
	servicesMu.Unlock()
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Socket is the service's socket, resolved.
func (s *Service) Socket() string { return s.socket }

// Access gives the edit step at path, on the CLI cli, its access to the
// service: a new token, which revokes any earlier step's. A Codex step is
// given it only once the Codex socket probe has passed, with the run's
// pinned Codex: a failed probe refuses the step.
func (s *Service) Access(_ context.Context, path, cli string) (model.CheckAccess, error) {
	if cli == "codex" {
		if err := s.probeCodex(); err != nil {
			return model.CheckAccess{}, err
		}
	}
	token, err := newToken()
	if err != nil {
		return model.CheckAccess{}, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	g := &grant{step: path, token: token, ctx: ctx, cancel: cancel}
	s.mu.Lock()
	previous := s.active
	s.active = g
	s.mu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	end := func() {
		s.mu.Lock()
		if s.active == g {
			s.active = nil
		}
		s.mu.Unlock()
		g.cancel()
	}
	env := []string{model.EnvCheckSocket + "=" + s.socket, model.EnvCheckRun + "=" + s.runID,
		model.EnvCheckStep + "=" + path, model.EnvCheckToken + "=" + token}
	return model.CheckAccess{Env: env, Socket: s.socket, End: end}, nil
}

func newToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Close stops serving, ends every request that runs, and removes the
// socket.
func (s *Service) Close() error {
	servicesMu.Lock()
	if services[s.runDir] == s {
		delete(services, s.runDir)
	}
	servicesMu.Unlock()
	s.cancel()
	err := s.listener.Close()
	s.wg.Wait()
	if rmErr := os.Remove(s.socket); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) && err == nil {
		err = rmErr
	}
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return err
}

func (s *Service) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { _ = conn.Close() }()
			s.handle(conn)
		}()
	}
}

// frames writes the answer's frames to a connection, one at a time.
type frames struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func (f *frames) send(fr Frame) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.enc.Encode(fr)
}

// Write sends p as an output frame.
func (f *frames) Write(p []byte) (int, error) {
	f.send(Frame{Output: string(p)})
	return len(p), nil
}

func (s *Service) handle(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(conn, 1<<20)).ReadBytes('\n')
	if len(line) == 0 && err != nil {
		return // a connection that sent nothing, as the Codex probe's
	}
	_ = conn.SetReadDeadline(time.Time{})
	out := &frames{enc: json.NewEncoder(conn)}
	var req serviceRequest
	if err := json.Unmarshal(line, &req); err != nil {
		s.refuse(out, req, "the request is not one JSON line: "+err.Error())
		return
	}
	g, reason := s.check(req)
	if g == nil {
		s.refuse(out, req, reason)
		return
	}
	// The request ends with the step, or the run.
	ctx, cancel := context.WithCancel(g.ctx)
	defer cancel()
	go func() {
		// A client that goes away ends its request.
		_, _ = io.Copy(io.Discard, conn)
		cancel()
	}()
	fr, err := s.run(ctx, g, req, out)
	if err != nil {
		var ref *lima.Refusal
		if errors.As(err, &ref) {
			out.send(Frame{Error: ref.Reason, Next: ref.Next})
			return
		}
		out.send(Frame{Error: err.Error()})
		return
	}
	fr.Done = true
	out.send(fr)
}

// check is the grant req comes with, or why it is refused: the service
// accepts a request only from the edit step that is running, with its token,
// in this run.
func (s *Service) check(req serviceRequest) (*grant, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g, ok := s.checks[req.Step]; ok && req.Run == s.runID {
		// A mobile check's grant: device operations only.
		switch {
		case subtle.ConstantTimeCompare([]byte(req.Token), []byte(g.token)) != 1:
			return nil, "the request does not come from the check that is running (" + g.step + "): its token is not that check's"
		case req.Kind != KindDevice:
			return nil, "a check's command may ask the run only for device operations, not " + strconv.Quote(req.Kind)
		}
		return g, ""
	}
	switch {
	case req.Run != s.runID:
		return nil, "the request is for run " + strconv.Quote(req.Run) + ", and this is run " + s.runID + "'s check service"
	case s.active == nil:
		return nil, "no edit step of run " + s.runID + " is running: the check service runs requests only during one"
	case req.Step != s.active.step || subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.active.token)) != 1:
		return nil, "the request does not come from the edit step that is running (" + s.active.step + "): its token is not that step's"
	}
	return s.active, ""
}

// refusal is one line of RefusedFile.
type refusal struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	ID     string    `json:"id"`
	Step   string    `json:"step"`
	Reason string    `json:"reason"`
}

// refuse answers req with reason, and records it.
func (s *Service) refuse(out *frames, req serviceRequest, reason string) {
	// Once it is recorded.
	defer out.send(Frame{Error: "refused: " + reason, Next: "run prodcaptain check, task and exec only from the edit step the run gave them to"})
	fmt.Fprintf(s.log, "prodcaptain: the check service refused a %s request: %s\n", req.Kind, reason)
	folder := filepath.Join(s.runDir, AgentDir)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return
	}
	data, err := json.Marshal(refusal{At: time.Now().UTC(), Kind: req.Kind, ID: req.ID, Step: req.Step, Reason: reason})
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(folder, RefusedFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the run's own folder
	if err != nil {
		return
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Close()
}

// project is the project the service serves, and its checks: the run's, or a
// diagnosis's.
func (s *Service) project() (*profile.Profile, []profile.Check, error) {
	if s.profile != nil {
		return profileChecks(s.profile)
	}
	return project(s.home, s.runDir)
}

// run runs req, with its output to out, and returns its last frame.
func (s *Service) run(ctx context.Context, g *grant, req serviceRequest, out *frames) (Frame, error) {
	p, list, err := s.project()
	if err != nil {
		return Frame{}, err
	}
	rt, err := p.Runtime()
	if err != nil {
		return Frame{}, err
	}
	tr := taskRunner{r: s.r, home: s.home, project: p, runDir: s.runDir, worktree: s.worktree, agent: true,
		vm: func() (*lima.Session, error) { return s.r.session(s.home, p, rt, s.runDir, s.worktree) }}
	folder := filepath.Join(s.runDir, AgentDir)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return Frame{}, err
	}
	switch req.Kind {
	case KindCheck:
		c, err := checkByID(list, req.ID)
		if err != nil {
			return Frame{}, err
		}
		return s.record(folder, c.ID, c.Command, c.NotApplicableReason != nil, out, func(w io.Writer, outPath string) (ran, error) {
			// The agent reads the tests' output as text, as the log shows it.
			w, stream := skipsWriter(c, w)
			if stream != nil {
				defer func() { _ = stream.Flush() }()
			}
			if c.Runtime {
				vm, err := tr.vm()
				if err != nil {
					return ran{}, err
				}
				return runInVM(ctx, vm, c.Command, c.TimeoutS, w, outPath)
			}
			// An agent's check never has the network (brief, Security).
			c.Network = false
			spec, err := s.r.specFor(ctx, s.home, p.ID, s.worktree, c, true)
			if err != nil {
				return ran{}, err
			}
			if len(c.Devices) > 0 {
				// A mobile check reaches its devices through this service,
				// with a grant of its own (ADR-025).
				env, end, err := s.checkGrant(c)
				if err != nil {
					return ran{}, err
				}
				defer end()
				mobileSpec(&spec, s.socket, env)
				// And the services the run started, on the Mac's 127.0.0.1.
				tasks, err := p.Tasks()
				if err != nil {
					return ran{}, err
				}
				ports, err := forwardServices(ctx, tr, tasks, w)
				if err != nil {
					return ran{}, err
				}
				spec.Env = append(spec.Env, ports...)
			}
			got, err := s.r.runTo(ctx, spec, c, w, outPath)
			if got.next == NetworkHint {
				got.next += "; an agent's check never has the network, so leave this check to the factory's checks"
			}
			return got, err
		})
	case KindTask:
		tasks, err := p.Tasks()
		if err != nil {
			return Frame{}, err
		}
		t, err := profile.TaskByID(tasks, req.ID)
		if err != nil {
			return Frame{}, err
		}
		return s.record(folder, "task-"+t.ID, t.Command, false, out, func(w io.Writer, outPath string) (ran, error) {
			return tr.run(ctx, t, w, outPath)
		})
	case KindExec:
		if rt == nil {
			return Frame{}, &lima.Refusal{Reason: "the project has no runtime, and prodcaptain exec runs a command only in a project's VM",
				Next: "run its checks with prodcaptain check <id>; the operator gives the project a runtime with prodcaptain profile runtime lima"}
		}
		if len(req.Argv) == 0 {
			return Frame{}, errors.New("prodcaptain exec needs a command: prodcaptain exec -- <command>")
		}
		command := shellJoin(req.Argv)
		if len(req.Argv) == 1 {
			// One word is a command line of its own, as bash -c reads it.
			command = req.Argv[0]
		}
		s.mu.Lock()
		s.execs++
		n := s.execs
		s.mu.Unlock()
		return s.record(folder, fmt.Sprintf("exec-%d", n), command, false, out, func(w io.Writer, outPath string) (ran, error) {
			vm, err := tr.vm()
			if err != nil {
				return ran{}, err
			}
			return runInVM(ctx, vm, command, int(ExecTimeout/time.Second), w, outPath)
		})
	case KindDevice:
		s.mu.Lock()
		s.devices++
		n := s.devices
		s.mu.Unlock()
		command := "prodcaptain device " + req.ID + " " + shellJoin(req.Argv)
		return s.record(folder, fmt.Sprintf("device-%d", n), command, false, out, func(w io.Writer, outPath string) (ran, error) {
			return s.runDevice(ctx, g, p, list, req.ID, req.Argv, w, outPath)
		})
	}
	return Frame{}, fmt.Errorf("the check service runs check, task, exec and device requests, not %q", req.Kind)
}

// record runs fn with its output to name.out in folder and to out, and
// writes its AgentRecord to name.json: never delivery evidence.
func (s *Service) record(folder, name, command string, notApplicable bool, out *frames, fn func(io.Writer, string) (ran, error)) (Frame, error) {
	rec := AgentRecord{ID: name, Command: command, Status: StatusNotApplicable, RanAt: time.Now().UTC()}
	if !notApplicable {
		outPath := filepath.Join(folder, name+".out")
		f, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- the run's own folder
		if err != nil {
			return Frame{}, err
		}
		got, err := fn(io.MultiWriter(f, out), outPath)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return Frame{}, err
		}
		rec.Status, rec.Exit, rec.DurationMS, rec.OutputPath, rec.Next = got.status, got.exit, got.duration, &outPath, got.next
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return Frame{}, err
	}
	path := filepath.Join(folder, name+".json")
	if err := writeJSON(path, append(data, '\n')); err != nil {
		return Frame{}, err
	}
	return Frame{Exit: rec.Exit, Status: rec.Status, Record: path, Next: rec.Next}, nil
}

// Reply is the end of the service's answer to a request.
type Reply struct {
	Exit   *int
	Status string
	Record string
	Next   string
}

// ErrNoService is a command run outside an edit step the run gave the check
// service to.
var ErrNoService = errors.New("no check service: prodcaptain check, task and exec run only during a run's edit step, which gives them the run's check service")

// Ask sends a request to the run's check service, as getenv's environment
// names it, and copies the command's output to out as it comes. An error
// with a lima.Refusal is a refusal with its next action.
func Ask(ctx context.Context, getenv func(string) string, kind, id string, argv []string, out io.Writer) (Reply, error) {
	socket := getenv(model.EnvCheckSocket)
	if socket == "" {
		return Reply{}, ErrNoService
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return Reply{}, fmt.Errorf("reach the run's check service: %w", err)
	}
	defer func() { _ = conn.Close() }()
	req := serviceRequest{Run: getenv(model.EnvCheckRun), Step: getenv(model.EnvCheckStep), Token: getenv(model.EnvCheckToken), Kind: kind, ID: id, Argv: argv}
	data, err := json.Marshal(req)
	if err != nil {
		return Reply{}, err
	}
	if _, err := conn.Write(append(data, '\n')); err != nil {
		return Reply{}, fmt.Errorf("send the request to the run's check service: %w", err)
	}
	dec := json.NewDecoder(conn)
	for {
		var fr Frame
		if err := dec.Decode(&fr); err != nil {
			return Reply{}, fmt.Errorf("the run's check service ended its answer early: %w", err)
		}
		switch {
		case fr.Error != "":
			return Reply{}, &lima.Refusal{Reason: fr.Error, Next: fr.Next}
		case fr.Done:
			return Reply{Exit: fr.Exit, Status: fr.Status, Record: fr.Record, Next: fr.Next}, nil
		case fr.Output != "":
			if _, err := io.WriteString(out, fr.Output); err != nil {
				return Reply{}, err
			}
		}
	}
}

// codexProbeFn, when set, replaces the Codex socket probe: only a test binary
// that acts as prodcaptain sets it (UseCodexProbe).
var codexProbeFn func(ctx context.Context, codex, socket string) error

// UseCodexProbe makes the check service probe Codex's sandbox with fn, in
// this process. Only a test binary that acts as prodcaptain calls it, before
// it starts, where no pinned Codex runs; no input at run time can.
func UseCodexProbe(fn func(ctx context.Context, codex, socket string) error) { codexProbeFn = fn }

// probeCodex runs the Codex socket probe once per service.
func (s *Service) probeCodex() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.codexProbed {
		return s.codexErr
	}
	codex := ""
	if s.cliPath != nil {
		codex = s.cliPath("codex")
	}
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
	defer cancel()
	var err error
	if codex == "" {
		err = errors.New("the run recorded no Codex")
	} else if codexProbeFn != nil {
		err = codexProbeFn(ctx, codex, s.socket)
	} else {
		err = ProbeCodex(ctx, codex, s.socket)
	}
	if err != nil {
		err = fmt.Errorf("the Codex sandbox probe failed, so this Codex edit step is not given the run's check service: %w; "+
			"run the step on Claude with prodcaptain resume %s --role implementer --provider claude, or pin a Codex whose network_proxy the probe passes", err, s.runID)
	}
	s.codexProbed, s.codexErr = true, err
	return err
}

// The lines `prodcaptain internal socket-probe` prints.
const (
	probeAllowed = "socket-probe allowed reached"
	probeOther   = "socket-probe other refused"
	probePort    = "socket-probe port refused"
	probeFile    = "socket-probe file refused"
)

// ProbeCodex checks, with the pinned Codex at codex, that the permission
// profile an edit step gets (agentcli.CodexEditArgs) reaches the check
// service's socket and nothing else: from inside Codex's sandbox, a probe must
// reach socket, and be refused another socket, a port on the Mac's 127.0.0.1
// and a file the profile denies, as a credential's. network_proxy is experimental, so each pin must pass it
// (research note, Codex and the socket).
func ProbeCodex(ctx context.Context, codex, socket string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return probeCodexWith(ctx, codex, exe, socket)
}

// probeCodexWith is ProbeCodex, with the prodcaptain at exe as the probe.
func probeCodexWith(ctx context.Context, codex, exe, socket string) error {
	other := filepath.Join(filepath.Dir(socket), "probe-"+strconv.Itoa(os.Getpid())+".sock")
	_ = os.Remove(other)
	ol, err := net.Listen("unix", other)
	if err != nil {
		return err
	}
	defer func() { _ = ol.Close(); _ = os.Remove(other) }()
	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer func() { _ = tl.Close() }()
	go acceptAll(ol)
	go acceptAll(tl)
	port := strconv.Itoa(tl.Addr().(*net.TCPAddr).Port)
	denied := strings.TrimSuffix(other, ".sock") + ".denied"
	if err := os.WriteFile(denied, []byte("probe"), 0o600); err != nil {
		return err
	}
	defer func() { _ = os.Remove(denied) }()
	args := append(append(append([]string{}, agentcli.CodexNoUpdateArgs...), agentcli.CodexEditArgs(socket, []string{denied})...),
		"sandbox", "--", exe, "internal", "socket-probe", socket, other, port, denied)
	cmd := exec.CommandContext(ctx, codex, args...) // #nosec G204 -- the run's pinned Codex
	cmd.WaitDelay = 5 * time.Second
	got, err := cmd.CombinedOutput()
	text := string(got)
	var missing []string
	for _, want := range []string{probeAllowed, probeOther, probePort, probeFile} {
		if !strings.Contains(text, want) {
			missing = append(missing, strings.TrimPrefix(want, "socket-probe "))
		}
	}
	if len(missing) > 0 {
		if err == nil {
			err = errors.New("the probe did not see " + strings.Join(missing, ", "))
		}
		return fmt.Errorf("codex sandbox: %w: %s", err, strings.TrimSpace(text))
	}
	return nil
}

func acceptAll(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_ = c.Close()
	}
}

// SocketProbe is `prodcaptain internal socket-probe <allowed> <other> <port>
// <denied>`, which ProbeCodex runs inside Codex's sandbox: it tries each, and
// prints what it found. It exits 0 only when the allowed socket was reached,
// and the others and the denied file refused.
func SocketProbe(args []string, out io.Writer) int {
	if len(args) != 4 {
		fmt.Fprintln(out, "usage: prodcaptain internal socket-probe <allowed-socket> <other-socket> <port> <denied-file>")
		return 2
	}
	try := func(network, addr string) bool {
		c, err := net.DialTimeout(network, addr, 3*time.Second)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	}
	result := map[bool]string{true: "reached", false: "refused"}
	allowed, other, port := try("unix", args[0]), try("unix", args[1]), try("tcp", "127.0.0.1:"+args[2])
	fmt.Fprintln(out, "socket-probe allowed", result[allowed])
	fmt.Fprintln(out, "socket-probe other", result[other])
	_, err := os.ReadFile(args[3])
	file := err == nil
	fmt.Fprintln(out, "socket-probe port", result[port])
	fmt.Fprintln(out, "socket-probe file", map[bool]string{true: "read", false: "refused"}[file])
	if allowed && !other && !port && !file {
		return 0
	}
	return 1
}

// Serve is how the run's driver serves its check service (runs.
// SetCheckService): one per driver, closed when it exits.
func Serve(runDir, worktree string, log io.Writer, cliPath func(string) string) (runs.CheckService, error) {
	return StartService(runDir, worktree, Runner{}, log, cliPath)
}
