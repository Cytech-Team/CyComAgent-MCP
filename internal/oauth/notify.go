package oauth

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// DesktopNotify shows a local notification. env is the desktop session
// environment, which a background service does not have by itself.
func DesktopNotify(env func() []string) func(title, body string) error {
	return func(title, body string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var cmd *exec.Cmd
		switch {
		case isTermux():
			cmd = exec.CommandContext(ctx, "termux-notification", "--title", title, "--content", body)
		case runtime.GOOS == "darwin":
			cmd = exec.CommandContext(ctx, "osascript",
				"-e", "on run argv",
				"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
				"-e", "end run", title, body)
		case runtime.GOOS == "linux":
			cmd = exec.CommandContext(ctx, "notify-send", "--urgency=critical", "--expire-time=120000", "--app-name=CyComAgent", title, body)
			environ := os.Environ()
			if env != nil {
				environ = env()
			}
			if !strings.Contains("\n"+strings.Join(environ, "\n"), "\nDBUS_SESSION_BUS_ADDRESS=") {
				environ = append(environ, fmt.Sprintf("DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/%d/bus", os.Getuid()))
			}
			cmd.Env = environ
		default:
			return fmt.Errorf("desktop notification is not supported on %s", runtime.GOOS)
		}
		return cmd.Run()
	}
}

func isTermux() bool { return strings.Contains(os.Getenv("PREFIX"), "com.termux") }
