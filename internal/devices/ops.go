package devices

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/profile"
)

// Usage lists the device operations, as `prodcaptain device` takes them.
const Usage = `prodcaptain device <ios|android> <operation> [--device=<id>]
  info                         the device assigned to the run
  install <app>                install the app at <app>, a path in the worktree (.app or .apk)
  launch <app-id>              launch the app with that bundle ID or package
  open-url <url>               open the URL, such as a deep link
  tap <x> <y>                  tap the screen at the point
  swipe <x1> <y1> <x2> <y2>    swipe from one point to the other
  type <text>                  type the text
  ui                           print the screen's elements
  screenshot <path>            save a PNG of the screen at <path>, a path in the worktree
  logs                         print the device's recent logs
  reset <app-id>               remove the app and its data
  reverse <port>               (android) let the emulator reach the Mac's 127.0.0.1:<port> at its own 127.0.0.1:<port>`

// opTimeout bounds one device operation.
const opTimeout = 5 * time.Minute

var (
	appIDRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	numberRe = regexp.MustCompile(`^[0-9]{1,5}$`)
	urlRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:[^\s]+$`)
)

// Do runs one device operation, argv, on the run's device of platform, which
// it boots first when needed, with the tool's output to out. It returns the
// tool's exit status. A --device=<id> that names any other device than the
// one assigned to the run is refused, and the operation never runs: no
// operation reaches a device outside the run's assignment.
func (s *Session) Do(ctx context.Context, platform string, argv []string, out io.Writer) (int, error) {
	var named string
	var args []string
	for _, a := range argv {
		if v, ok := strings.CutPrefix(a, "--device="); ok {
			named = v
			continue
		}
		args = append(args, a)
	}
	if len(args) == 0 {
		return -1, refuse("prodcaptain device needs an operation", "use one of:\n"+Usage)
	}
	op, rest := args[0], args[1:]
	if err := validate(platform, op, rest); err != nil {
		return -1, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, err := s.ensure(ctx, platform, out)
	if err != nil {
		return -1, err
	}
	if named != "" && named != dev.ID {
		return -1, refuse(fmt.Sprintf("the device %q is not assigned to this run: its %s device is %s, and no operation reaches another", named, platform, dev.ID),
			"leave out --device, or give --device="+dev.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	if op == "info" {
		fmt.Fprintf(out, "%s %s\n", platform, dev.ID)
		return 0, nil
	}
	if platform == profile.PlatformIOS {
		return s.iosOp(ctx, dev.ID, op, rest, out)
	}
	return s.androidOp(ctx, dev.ID, op, rest, out)
}

// validate refuses an operation, or arguments, the device doesn't take.
func validate(platform, op string, args []string) error {
	bad := func(want string) error {
		return refuse(fmt.Sprintf("prodcaptain device %s %s takes %s", platform, op, want), "use one of:\n"+Usage)
	}
	count := map[string]int{"info": 0, "install": 1, "launch": 1, "open-url": 1, "tap": 2, "swipe": 4, "type": 1, "ui": 0,
		"screenshot": 1, "logs": 0, "reset": 1, "reverse": 1}
	n, ok := count[op]
	switch {
	case !ok:
		return refuse(fmt.Sprintf("prodcaptain device has no operation %q", op), "use one of:\n"+Usage)
	case op == "reverse" && platform != profile.PlatformAndroid:
		return refuse("reverse is for the Android emulator: the iOS Simulator reaches the Mac's 127.0.0.1 itself", "leave it out for iOS")
	case len(args) != n:
		return bad(strconv.Itoa(n) + " arguments")
	}
	switch op {
	case "launch", "reset":
		if !appIDRe.MatchString(args[0]) {
			return bad("one bundle ID or package, such as com.example.app")
		}
	case "open-url":
		if !urlRe.MatchString(args[0]) {
			return bad("one URL with a scheme and no spaces")
		}
	case "tap", "swipe", "reverse":
		for _, a := range args {
			if !numberRe.MatchString(a) {
				return bad("whole numbers")
			}
		}
	case "type":
		if args[0] == "" || strings.ContainsFunc(args[0], func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return bad("one line of text")
		}
	case "install", "screenshot":
		if !filepath.IsLocal(args[0]) {
			return bad("a path relative to the worktree, with no .. segment")
		}
	}
	return nil
}

// inWorktree is rel inside the worktree, resolved: a path whose folders
// lead out of the worktree through a link is refused. For a file to write,
// its folder is made.
func (s *Session) inWorktree(rel string, write bool) (string, error) {
	base, err := filepath.EvalSymlinks(s.worktree)
	if err != nil {
		return "", err
	}
	path := filepath.Join(base, filepath.FromSlash(rel))
	dir := filepath.Dir(path)
	if write {
		if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- a folder of the worktree
			return "", err
		}
	}
	check := path
	if write {
		check = dir
	}
	real, err := filepath.EvalSymlinks(check)
	if errors.Is(err, fs.ErrNotExist) {
		return "", refuse(rel+" does not exist in the worktree", "build the app first, and give its path relative to the worktree")
	}
	if err != nil {
		return "", err
	}
	if r, err := filepath.Rel(base, real); err != nil || (r != "." && !filepath.IsLocal(r)) {
		return "", refuse(rel+" leads out of the worktree through a link", "give a path inside the worktree")
	}
	return path, nil
}

// iosOp runs op on the simulator udid: simctl for every operation but
// input and reading the screen's elements, which go through idb.
func (s *Session) iosOp(ctx context.Context, udid, op string, args []string, out io.Writer) (int, error) {
	xcrun, idb := s.tools.Xcrun, s.tools.IDB
	needIDB := func() error {
		if idb == "" {
			return refuse("idb is not installed, and iOS input and reading the screen go through it", IDBFix)
		}
		return nil
	}
	switch op {
	case "install":
		path, err := s.inWorktree(args[0], false)
		if err != nil {
			return -1, err
		}
		return run(ctx, out, xcrun, "simctl", "install", udid, path)
	case "launch":
		return run(ctx, out, xcrun, "simctl", "launch", udid, args[0])
	case "open-url":
		return run(ctx, out, xcrun, "simctl", "openurl", udid, args[0])
	case "tap":
		if err := needIDB(); err != nil {
			return -1, err
		}
		return run(ctx, out, idb, "ui", "tap", "--udid", udid, args[0], args[1])
	case "swipe":
		if err := needIDB(); err != nil {
			return -1, err
		}
		return run(ctx, out, idb, "ui", "swipe", "--udid", udid, args[0], args[1], args[2], args[3])
	case "type":
		if err := needIDB(); err != nil {
			return -1, err
		}
		return run(ctx, out, idb, "ui", "text", "--udid", udid, "--", args[0])
	case "ui":
		if err := needIDB(); err != nil {
			return -1, err
		}
		return run(ctx, out, idb, "ui", "describe-all", "--udid", udid)
	case "screenshot":
		path, err := s.inWorktree(args[0], true)
		if err != nil {
			return -1, err
		}
		return run(ctx, out, xcrun, "simctl", "io", udid, "screenshot", "--type=png", path)
	case "logs":
		return run(ctx, out, xcrun, "simctl", "spawn", udid, "log", "show", "--last", "5m", "--style", "compact")
	case "reset":
		exit, err := run(ctx, io.Discard, xcrun, "simctl", "terminate", udid, args[0])
		if err != nil {
			return exit, err
		}
		return run(ctx, out, xcrun, "simctl", "uninstall", udid, args[0])
	}
	return -1, refuse("prodcaptain device ios has no operation "+op, "use one of:\n"+Usage)
}

// androidOp runs op on the emulator serial, with adb -s serial. What adb
// runs in the device's shell is quoted for it.
func (s *Session) androidOp(ctx context.Context, serial, op string, args []string, out io.Writer) (int, error) {
	adb := s.tools.ADB
	shell := func(words ...string) (int, error) {
		quoted := make([]string, len(words))
		for i, w := range words {
			quoted[i] = quote(w)
		}
		return run(ctx, out, adb, "-s", serial, "shell", strings.Join(quoted, " "))
	}
	switch op {
	case "install":
		path, err := s.inWorktree(args[0], false)
		if err != nil {
			return -1, err
		}
		return run(ctx, out, adb, "-s", serial, "install", "-r", path)
	case "launch":
		return shell("monkey", "-p", args[0], "-c", "android.intent.category.LAUNCHER", "1")
	case "open-url":
		return shell("am", "start", "-W", "-a", "android.intent.action.VIEW", "-d", args[0])
	case "tap":
		return shell("input", "tap", args[0], args[1])
	case "swipe":
		return shell("input", "swipe", args[0], args[1], args[2], args[3])
	case "type":
		// input text reads %s as a space.
		return shell("input", "text", strings.ReplaceAll(args[0], " ", "%s"))
	case "ui":
		return run(ctx, out, adb, "-s", serial, "exec-out", "uiautomator", "dump", "/dev/tty")
	case "screenshot":
		path, err := s.inWorktree(args[0], true)
		if err != nil {
			return -1, err
		}
		return screencap(ctx, adb, serial, path, out)
	case "logs":
		return run(ctx, out, adb, "-s", serial, "logcat", "-d", "-t", "2000")
	case "reset":
		return shell("pm", "clear", args[0])
	case "reverse":
		return run(ctx, out, adb, "-s", serial, "reverse", "tcp:"+args[0], "tcp:"+args[0])
	}
	return -1, refuse("prodcaptain device android has no operation "+op, "use one of:\n"+Usage)
}

// screencap saves a PNG of the emulator's screen at path.
func screencap(ctx context.Context, adb, serial, path string, out io.Writer) (int, error) {
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644) // #nosec G302 G304 -- a file of the worktree the check names
	if err != nil {
		return -1, err
	}
	cmd := exec.CommandContext(ctx, adb, "-s", serial, "exec-out", "screencap", "-p") // #nosec G204 -- adb, with the run's serial
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout, cmd.Stderr = f, out
	err = cmd.Run()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	exit, err := exitOf(err)
	if err != nil || exit != 0 {
		_ = os.Remove(tmp)
		return exit, err
	}
	fmt.Fprintf(out, "saved %s\n", path)
	return 0, os.Rename(tmp, path)
}

// run runs exe with args, its output to out, and returns its exit status.
func run(ctx context.Context, out io.Writer, exe string, args ...string) (int, error) {
	if exe == "" {
		return -1, errors.New("the device tool is not installed")
	}
	cmd := exec.CommandContext(ctx, exe, args...) // #nosec G204 -- a device tool, with the run's device ID
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout, cmd.Stderr = out, out
	return exitOf(cmd.Run())
}

// exitOf is a finished command's exit status; an error is a command that
// didn't run or was ended.
func exitOf(err error) (int, error) {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return exit.ExitCode(), nil
	}
	return -1, err
}

// quote is s as one word of the device's shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
