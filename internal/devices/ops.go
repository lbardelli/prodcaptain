package devices

import (
	"bytes"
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
// tool's exit status. A --device=<id> is compared with the run's own device,
// once that is booted: any other is refused before the operation runs, so no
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

// Every access of a device operation to the worktree goes through an
// os.Root of it: a link a check placed in the worktree never leads a write,
// or a device tool, outside it, whatever it points at and whenever it was
// placed. A device tool never gets a path in the worktree: it reads an app
// from, and writes a screenshot to, a fresh folder ProdCaptain makes outside
// it.

// pathRefusal is the refusal of rel, a path the worktree's root can't give:
// missing, or leading out of the worktree through a link.
func pathRefusal(rel string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return refuse(rel+" does not exist in the worktree", "build the app first, and give its path relative to the worktree")
	}
	return refuse(fmt.Sprintf("%s can't be used in the worktree: %v", rel, err), "give a path inside the worktree, with no link that leads out of it")
}

// localPath is rel, a path validate let through, as the worktree's root
// takes it.
func localPath(rel string) string { return filepath.Clean(filepath.FromSlash(rel)) }

// save writes the file rel of the worktree with what fill writes, when fill
// returns 0: into a fresh rel.part, made with O_EXCL after any file or link
// of that name is removed, then renamed to rel, which replaces a file or a
// link there and never follows it. A folder of rel is made in the worktree.
func (s *Session) save(rel string, out io.Writer, fill func(w *os.File) (int, error)) (int, error) {
	root, err := os.OpenRoot(s.worktree)
	if err != nil {
		return -1, err
	}
	defer root.Close()
	name := localPath(rel)
	if dir := filepath.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return -1, pathRefusal(rel, err)
		}
	}
	part := name + ".part"
	if err := root.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return -1, pathRefusal(rel+".part", err)
	}
	f, err := root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return -1, pathRefusal(rel+".part", err)
	}
	exit, err := fill(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil || exit != 0 {
		_ = root.Remove(part)
		return exit, err
	}
	if err := root.Rename(part, name); err != nil {
		_ = root.Remove(part)
		return -1, pathRefusal(rel, err)
	}
	fmt.Fprintf(out, "saved %s\n", filepath.ToSlash(name))
	return 0, nil
}

// stage copies the app rel, a file or a folder, from the worktree into a
// fresh folder outside it, for the device tool to install: a link in it that
// leads out of the worktree is refused, a link to a file in it is copied as
// that file, and a link to a folder is refused. done removes the copy.
func (s *Session) stage(rel string) (path string, done func(), err error) {
	root, err := os.OpenRoot(s.worktree)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	name := localPath(rel)
	info, err := root.Stat(name)
	if err != nil {
		return "", nil, pathRefusal(rel, err)
	}
	tmp, err := os.MkdirTemp("", "prodcaptain-app-")
	if err != nil {
		return "", nil, err
	}
	done = func() { _ = os.RemoveAll(tmp) }
	dest := filepath.Join(tmp, filepath.Base(name))
	if info.IsDir() {
		err = copyTree(root, rel, name, dest)
	} else {
		err = copyFile(root, rel, name, dest)
	}
	if err != nil {
		done()
		return "", nil, err
	}
	return dest, done, nil
}

// copyTree copies the folder name of root to dest.
func copyTree(root *os.Root, rel, name, dest string) error {
	return fs.WalkDir(root.FS(), filepath.ToSlash(name), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return pathRefusal(rel, err)
		}
		sub, err := filepath.Rel(name, filepath.FromSlash(p))
		if err != nil {
			return err
		}
		target := filepath.Join(dest, sub)
		if d.IsDir() {
			return os.Mkdir(target, 0o700)
		}
		return copyFile(root, rel, filepath.FromSlash(p), target)
	})
}

// copyFile copies the file name of root to dest, following a link only
// inside the worktree; anything but a regular file is refused.
func copyFile(root *os.Root, rel, name, dest string) error {
	src, err := root.Open(name)
	if err != nil {
		return pathRefusal(rel, err)
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return refuse(fmt.Sprintf("%s holds %s, which is not a file", rel, filepath.ToSlash(name)), "give an app whose links, if any, lead to files inside it")
	}
	dst, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()|0o600) // #nosec G304 -- a fresh folder of ProdCaptain's
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	return err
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
		path, done, err := s.stage(args[0])
		if err != nil {
			return -1, err
		}
		defer done()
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
		return readUI(ctx, out, "", func() { s.wakeAccessibility(ctx, udid) }, idb, "ui", "describe-all", "--udid", udid)
	case "screenshot":
		return s.save(args[0], out, func(w *os.File) (int, error) {
			tmp, err := os.MkdirTemp("", "prodcaptain-shot-")
			if err != nil {
				return -1, err
			}
			defer os.RemoveAll(tmp)
			shot := filepath.Join(tmp, "screen.png")
			exit, err := run(ctx, out, xcrun, "simctl", "io", udid, "screenshot", "--type=png", shot)
			if err != nil || exit != 0 {
				return exit, err
			}
			src, err := os.Open(shot) // #nosec G304 -- the fresh folder above
			if err != nil {
				return -1, err
			}
			defer src.Close()
			_, err = io.Copy(w, src)
			return 0, err
		})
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
		path, done, err := s.stage(args[0])
		if err != nil {
			return -1, err
		}
		defer done()
		return run(ctx, out, adb, "-s", serial, "install", "-r", path)
	case "launch":
		// Without --pct-syskeys 0, monkey refuses a device with no physical
		// system keys, as many AVDs are.
		return shell("monkey", "--pct-syskeys", "0", "-p", args[0], "-c", "android.intent.category.LAUNCHER", "1")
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
		// uiautomator exits 0 with only an error when it can't read the
		// screen.
		return readUI(ctx, out, "<hierarchy", nil, adb, "-s", serial, "exec-out", "uiautomator", "dump", "/dev/tty")
	case "screenshot":
		return s.save(args[0], out, func(w *os.File) (int, error) { return screencap(ctx, adb, serial, w, out) })
	case "logs":
		return run(ctx, out, adb, "-s", serial, "logcat", "-d", "-t", "2000")
	case "reset":
		return shell("pm", "clear", args[0])
	case "reverse":
		return run(ctx, out, adb, "-s", serial, "reverse", "tcp:"+args[0], "tcp:"+args[0])
	}
	return -1, refuse("prodcaptain device android has no operation "+op, "use one of:\n"+Usage)
}

// uiTries is how many times ui asks for the screen's elements, uiPause apart:
// uiautomator gives none while the screen moves, and the simulator's
// accessibility service may not answer at once.
const (
	uiTries = 6
	uiPause = time.Second
)

// wakeAccessibility turns off the accessibility settings of the simulator
// udid, so that idb turns them on again when it next reads the screen. The
// simulator keeps them on across a restart, and its accessibility service may
// then name no frontmost application, however long one waits, until they
// change. A failure shows as the next try's.
func (s *Session) wakeAccessibility(ctx context.Context, udid string) {
	for _, key := range []string{"AccessibilityEnabled", "ApplicationAccessibilityEnabled"} {
		_, _ = output(ctx, s.tools.Xcrun, "simctl", "spawn", udid, "defaults", "write", "com.apple.Accessibility", key, "-bool", "false")
	}
}

// readUI prints the elements of the device's screen that exe with args gives.
// An answer without want is a failure: an empty screen would read as one with
// nothing on it. Before each new try it calls wake, if any.
func readUI(ctx context.Context, out io.Writer, want string, wake func(), exe string, args ...string) (int, error) {
	var got bytes.Buffer
	for try := range uiTries {
		if try > 0 {
			if wake != nil {
				wake()
			}
			select {
			case <-ctx.Done():
				return -1, ctx.Err()
			case <-time.After(uiPause):
			}
		}
		got.Reset()
		code, err := run(ctx, &got, exe, args...)
		if err != nil {
			_, _ = out.Write(got.Bytes())
			return code, err
		}
		if code == 0 && strings.Contains(got.String(), want) {
			_, err := out.Write(got.Bytes())
			return 0, err
		}
	}
	fmt.Fprintf(out, "%s\nprodcaptain: the device gave no elements in %d tries, as when the screen keeps moving; wait for it to stop, or take a screenshot and tap by position\n", tail(got.Bytes()), uiTries)
	return 1, nil
}

// screencap writes a PNG of the emulator's screen to w.
func screencap(ctx context.Context, adb, serial string, w *os.File, out io.Writer) (int, error) {
	if adb == "" {
		return -1, errors.New("the device tool is not installed")
	}
	cmd := exec.CommandContext(ctx, adb, "-s", serial, "exec-out", "screencap", "-p") // #nosec G204 -- adb, with the run's serial
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout, cmd.Stderr = w, out
	return exitOf(cmd.Run())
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
