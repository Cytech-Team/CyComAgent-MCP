//go:build linux

package sessionbridge

import (
	"os"
	"strings"
	"testing"
)

// On systemd-booted Plasma an XDG autostart entry runs in user@.service, where
// Run refuses to start. KDE must therefore be served by a plasma-workspace/env
// script, which is sourced inside the login session.
func TestPlasmaPackagingStartsBridgeInLoginSession(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile("../../" + path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if !strings.Contains(read("packaging/xdg/cycomagent-session-bridge.desktop"), "\nNotShowIn=KDE;\n") {
		t.Error("XDG autostart entry must be skipped on KDE")
	}
	env := read("packaging/plasma/cycomagent-session-bridge.sh")
	for _, want := range []string{"flock -n", "cycomagent-session-bridge.lock", "--session-bridge", "greeter"} {
		if !strings.Contains(env, want) {
			t.Errorf("plasma env script lacks %q", want)
		}
	}
	if !strings.Contains(read("scripts/install-systemd.sh"), "/etc/xdg/plasma-workspace/env/") {
		t.Error("installer does not install the plasma env script")
	}
}
