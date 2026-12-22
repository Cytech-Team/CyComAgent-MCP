package targets

import (
	"os"
	"strings"
	"testing"
)

func assertStrictHostKeyFirst(t *testing.T, args []string) {
	t.Helper()
	first := -1
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-o" && strings.HasPrefix(strings.ToLower(args[i+1]), "stricthostkeychecking=") {
			first = i + 1
			break
		}
	}
	if first < 0 || args[first] != "StrictHostKeyChecking=yes" {
		t.Fatalf("strict host key policy missing or not first: %#v", args)
	}
	for i := first + 1; i+1 < len(args); i++ {
		if args[i] == "-o" && strings.HasPrefix(strings.ToLower(args[i+1]), "stricthostkeychecking=") {
			t.Fatalf("target overrode host key policy: %#v", args)
		}
	}
}

func TestSSHHostKeyVerificationCannotBeOverriddenByTargetOptions(t *testing.T) {
	m := &Manager{}
	target := Target{Name: "peer", Transport: "ssh", Host: "127.0.0.1", Port: 22, Enabled: true, SSHOptions: []string{"StrictHostKeyChecking=no", "stricthostkeychecking=accept-new", "UserKnownHostsFile=/dev/null"}}
	assertStrictHostKeyFirst(t, m.sshArgs(target, 5))
	if isHostKeyPolicyOption("StrictHostKeyChecking no") == false || isHostKeyPolicyOption("ConnectTimeout=5") {
		t.Fatal("host-key option parser is incorrect")
	}
}

func TestSSHConnectionReuseIsPrivateAndOptional(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "m") // socket paths must stay short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	m := &Manager{file: dir + "/targets.json"}
	a := Target{Name: "a", Transport: "ssh", Host: "h", Port: 22}
	b := a
	b.IdentityFile = "/other"
	if x, y := m.muxArgs(a), m.muxArgs(b); len(x) == 0 || x[3] == y[3] {
		t.Fatalf("config change must use a new socket: %v %v", x, y)
	}
	info, err := os.Stat(dir + "/ssh")
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("socket directory must be private", err)
	}
}
