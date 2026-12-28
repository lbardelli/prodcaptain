package lima

import (
	"strconv"
	"strings"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/profile"
)

// settingsTemplate is the VM's Lima settings, as the proof on a real Mac
// used them, with its two corrections (research note, The VM):
//
//   - no mount: the worktree's files are copied in, without .git (Sync);
//   - no SSH key or agent of the operator's, and no proxy settings;
//   - every guest port ignored by Lima's port forwarding, so none opens on
//     the Mac;
//   - a user runner, uid 2000, with no sudo, and a rootless Docker Engine,
//     kept running with no session open;
//   - an nftables table only root can change, which refuses what runner and
//     its containers send to the Mac, private and link-local addresses, and,
//     with network off, the internet and DNS, for every guest user, as the
//     resolver runs as its own. Traffic is rejected, never dropped, so a
//     connection fails at once.
//
// The provisioning runs at every start, so a change of param.network takes
// effect at the next one. Docker Engine is installed at DockerVersion, and a
// start whose docker or dockerd reports another version fails.
//
// internal_netplanOptional is from Lima's own ubuntu-26.04 template: without
// it, the first boot waits two minutes for a network card that was renamed.
const settingsTemplate = `minimumLimaVersion: @MINIMUM@
vmType: vz
images:
- location: "@IMAGE@"
  arch: aarch64
  digest: "@DIGEST@"
cpus: @CPUS@
memory: @MEMORY@GiB
disk: @DISK@GiB
mounts: []
containerd: {system: false, user: false}
ssh: {loadDotSSHPubKeys: false, forwardAgent: false}
propagateProxyEnv: false
portForwards:
- guestIP: 0.0.0.0
  guestIPMustBeZero: false
  guestPortRange: [1, 65535]
  proto: any
  ignore: true
param: {network: "@NETWORK@", internal_netplanOptional: "true"}
provision:
- mode: system
  script: |
    #!/bin/bash
    set -eux -o pipefail
    id runner 2>/dev/null || useradd -m -u 2000 -s /bin/bash runner
    if ! command -v docker; then
      export DEBIAN_FRONTEND=noninteractive
      curl -fsSL https://get.docker.com | VERSION=@DOCKER@ sh
      systemctl disable --now docker.service docker.socket containerd.service || true
      systemctl mask docker.service docker.socket || true
      apt-get install -y uidmap dbus-user-session nftables nodejs npm
    fi
    [[ "$(docker --version)" == "Docker version @DOCKER@, "* ]]
    [[ "$(dockerd --version)" == "Docker version @DOCKER@, "* ]]
- mode: system
  script: |
    #!/bin/bash
    set -eux -o pipefail
    pub=reject; [ "{{.Param.network}}" = on ] && pub=accept
    dns=reject; [ "{{.Param.network}}" = on ] && dns=accept
    nft delete table inet prodcaptain 2>/dev/null || true
    nft -f - <<N
    table inet prodcaptain {
      chain out {
        type filter hook output priority 0; policy accept;
        oifname "lo" accept
        oifname != "lo" meta l4proto { tcp, udp } th dport 53 $dns
        meta skuid != { 2000, 100000-1000000 } accept
        ct state established,related accept
        ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 100.64.0.0/10 } reject
        ip6 daddr { fc00::/7, fe80::/10 } reject
        $pub
      }
    }
    N
    loginctl enable-linger runner
- mode: system
  script: |
    #!/bin/bash
    set -eux
    grep -q '^runner:' /etc/subuid || usermod --add-subuids 200000-265535 --add-subgids 200000-265535 runner
    [ -e /home/runner/.config/systemd/user/docker.service ] || runuser -l runner -c 'export XDG_RUNTIME_DIR=/run/user/2000; until [ -S $XDG_RUNTIME_DIR/bus ]; do sleep 1; done; dockerd-rootless-setuptool.sh install'
`

// Settings is the Lima settings of a project's VM, sized as rt says, with its
// internet on or off.
func Settings(rt profile.Runtime, network bool) string {
	cpus, memory, disk := rt.Size()
	value := "off"
	if network {
		value = "on"
	}
	return strings.NewReplacer("@IMAGE@", agentcli.GuestImageURL, "@DIGEST@", agentcli.GuestImageDigest, "@MINIMUM@", agentcli.MinLimaVersion, "@DOCKER@", agentcli.DockerVersion, "@CPUS@", strconv.Itoa(cpus),
		"@MEMORY@", strconv.Itoa(memory), "@DISK@", strconv.Itoa(disk), "@NETWORK@", value).Replace(settingsTemplate)
}
