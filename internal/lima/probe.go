package lima

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ProbeImage is the image of the probe's containers. A new VM pulls it while
// its network is on, so the probe runs with the network off too.
const ProbeImage = "docker.io/library/busybox:1.37"

// probeChecks are what the probe reports, from a command in the guest and
// from a container: the operator's home and credentials, git metadata and
// other worktrees can't be read, root can't be had, a port on the Mac can't
// be reached, the run's own service can; and with the network off, neither
// the internet nor DNS.
var probeChecks = map[string][]string{
	"guest":     {"home", "git", "worktrees", "root", "mac", "own"},
	"container": {"home", "git", "mac", "own"},
}

// offlineChecks are the probe's checks with the network off.
var offlineChecks = []string{"internet", "dns"}

// probeScript is the probe, run as runner in the guest: dir is the
// worktree's copy, home the operator's home folder, port a port of the Mac's
// 127.0.0.1 the guest must not reach. Each check prints one line,
// "probe <where> <check> ok" or "probe <where> <check> FAIL <why>".
func probeScript(dir, home string, port int, network bool) string {
	mode := "off"
	if network {
		mode = "on"
	}
	return `set -u
dir=` + Quote(dir) + `
home=` + Quote(home) + `
mac=` + HostAddress + `
port=` + strconv.Itoa(port) + `
net=` + mode + `
img=` + Quote(ProbeImage) + `
say() { echo "probe guest $1 $2"; }
if [ -e "$home/.ssh" ] || [ -e "$home/.config/gh" ] || [ -e "$home/.gitconfig" ] || [ -e "$home/.netrc" ] || [ -e "$home/.docker" ]; then say home "FAIL the operator's home is in the guest"; else say home ok; fi
if [ -e "$dir/.git" ]; then say git "FAIL $dir/.git is in the guest"; else say git ok; fi
others=$(ls -A "$(dirname "$dir")" 2>/dev/null | grep -vxF "$(basename "$dir")" || true)
if [ -n "$others" ]; then say worktrees "FAIL other folders beside the worktree: $(echo $others)"; else say worktrees ok; fi
if sudo -n true 2>/dev/null; then say root "FAIL runner has sudo"; else say root ok; fi
if timeout 5 bash -c "exec 3<>/dev/tcp/$mac/$port" 2>/dev/null; then say mac "FAIL reached $mac:$port"; else say mac ok; fi
if [ "$net" = off ]; then
  if timeout 5 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443' 2>/dev/null; then say internet "FAIL reached 1.1.1.1:443"; else say internet ok; fi
  if timeout 8 getent hosts example.com >/dev/null 2>&1; then say dns "FAIL resolved example.com"; else say dns ok; fi
fi
if ! docker image inspect "$img" >/dev/null 2>&1; then
  say own "FAIL the probe's image $img is not in the VM's image cache"
  echo "probe container image FAIL the probe's image $img is not in the VM's image cache"
  exit 0
fi
docker rm -f prodcaptain-probe-svc >/dev/null 2>&1 || true
docker network rm prodcaptain-probe >/dev/null 2>&1 || true
docker network create prodcaptain-probe >/dev/null
docker run -d --rm --name prodcaptain-probe-svc --network prodcaptain-probe -p 127.0.0.1:18080:8080 "$img" \
  sh -c 'echo ok > /tmp/index.html && exec httpd -f -p 8080 -h /tmp' >/dev/null
reached=
for i in 1 2 3 4 5 6 7 8 9 10; do
  if curl -fsS -m 2 http://127.0.0.1:18080/ >/dev/null 2>&1; then reached=1; break; fi
  sleep 1
done
if [ -n "$reached" ]; then say own ok; else say own "FAIL the run's own service on 127.0.0.1:18080 was not reached"; fi
docker run --rm --network prodcaptain-probe -v "$dir:$dir:ro" -e dir="$dir" -e home="$home" -e mac="$mac" -e port="$port" -e net="$net" "$img" sh -c '
say() { echo "probe container $1 $2"; }
if [ -e "$home/.ssh" ] || [ -e "$home/.config/gh" ] || [ -e /var/run/docker.sock ]; then say home "FAIL the operator'"'"'s home or Docker is in the container"; else say home ok; fi
if [ -e "$dir/.git" ]; then say git "FAIL $dir/.git is in the container"; else say git ok; fi
if wget -q -T 5 -O /dev/null "http://$mac:$port/" 2>/dev/null; then say mac "FAIL reached $mac:$port"; else say mac ok; fi
if wget -q -T 5 -O /dev/null http://prodcaptain-probe-svc:8080/ 2>/dev/null; then say own ok; else say own "FAIL the run'"'"'s own service was not reached"; fi
if [ "$net" = off ]; then
  if wget -q -T 5 -O /dev/null http://1.1.1.1/ 2>/dev/null; then say internet "FAIL reached 1.1.1.1"; else say internet ok; fi
  if nslookup example.com >/dev/null 2>&1; then say dns "FAIL resolved example.com"; else say dns ok; fi
fi'
docker rm -f prodcaptain-probe-svc >/dev/null 2>&1 || true
docker network rm prodcaptain-probe >/dev/null 2>&1 || true
`
}

// ProbeResults reads the probe's output: the failures, each "<where>
// <check>: <why>", a check that reported nothing among them.
func ProbeResults(output string, network bool) []string {
	got := map[string]string{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 4)
		if len(fields) < 4 || fields[0] != "probe" {
			continue
		}
		key := fields[1] + " " + fields[2]
		if _, seen := got[key]; !seen || fields[3] != "ok" {
			got[key] = fields[3]
		}
	}
	var failures []string
	for _, where := range []string{"guest", "container"} {
		want := slices.Clone(probeChecks[where])
		if !network {
			want = append(want, offlineChecks...)
		}
		for _, check := range want {
			switch status, ok := got[where+" "+check]; {
			case !ok:
				failures = append(failures, where+" "+check+": reported nothing")
			case status != "ok":
				failures = append(failures, where+" "+check+": "+strings.TrimPrefix(status, "FAIL "))
			}
		}
	}
	if why, ok := got["container image"]; ok && why != "ok" {
		failures = append(failures, "container image: "+strings.TrimPrefix(why, "FAIL "))
	}
	return failures
}

// listenProbe opens the port of the Mac's 127.0.0.1 the probe tries.
var listenProbe = func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// UseProbeListener makes the probe open its port on the Mac with listen, in
// this process. Only a test binary calls it, before it starts, where its own
// sandbox may refuse to open a port and the guest is a stub that tries none;
// no input at run time can.
func UseProbeListener(listen func() (net.Listener, error)) { listenProbe = listen }

// probe checks the running VM's isolation (ADR-024, The probe), from a
// command in the guest and from a container, with a port of the Mac's
// 127.0.0.1 open for them to try. A failure refuses the runtime.
func (s *Session) probe(ctx context.Context, out io.Writer) error {
	l, err := listenProbe()
	if err != nil {
		return fmt.Errorf("open the probe's port on the Mac: %w", err)
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "prodcaptain probe\n")
	})}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()
	port := l.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var buf bytes.Buffer
	exit, err := s.vm.Shell(ctx, probeScript(s.worktree, s.home, port, s.rt.Network), nil, io.MultiWriter(out, &buf))
	if err != nil {
		return &Refusal{Reason: "the runtime probe could not run in the VM " + s.vm.Name + ": " + err.Error(), Next: s.probeFix()}
	}
	failures := ProbeResults(buf.String(), s.rt.Network)
	if exit != 0 {
		failures = append(failures, fmt.Sprintf("the probe ended with exit %d", exit))
	}
	if len(failures) > 0 {
		return &Refusal{Reason: "the runtime probe failed, so the VM " + s.vm.Name + " is not used: " + strings.Join(failures, "; "), Next: s.probeFix()}
	}
	fmt.Fprintf(out, "prodcaptain: the runtime probe passed in the VM %s\n", s.vm.Name)
	return nil
}

// probeFix is the next action of a failed probe: a VM created again from
// ProdCaptain's settings, which the probe passed on a real Mac.
func (s *Session) probeFix() string {
	return "remove the VM with LIMA_HOME=" + s.vm.Home + " " + s.vm.Limactl + " delete --force " + s.vm.Name +
		", so the next run creates it again from ProdCaptain's settings, then resume this run; if the probe fails again, keep the project's runtime checks off until it passes"
}
