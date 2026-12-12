package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
)

const desktopUsage = `Desktop commands:
  cycom desktop status [id]              Workspace status
  cycom desktop list                     List workspaces (both engines)
  cycom desktop engines                  Show available engines and host-input policy
  cycom desktop start [flags]            Start the isolated workspace
      --id ID --engine auto|agent-workspace-linux|native-xvfb
      --purpose TEXT --width N --height N
  cycom desktop stop [id]                Stop a workspace and its apps
  cycom desktop cleanup                  Stop everything and remove stale runtimes
  cycom desktop present [id]             Show the viewer on a free output
  cycom desktop launch [flags] -- <cmd...>
      --id ID --name NAME --cwd DIR --wait-window
  cycom desktop capture [flags]          Capture the isolated desktop or current screen
      --target auto|agent_workspace|current --output PATH
  cycom desktop input [flags] <action>   Send text/key/click/mouse_move/scroll/...
      --target auto|agent_workspace|current --workspace ID --lease ID
  cycom desktop test start|status|cleanup ...
  cycom desktop lease request|status|release ...
  cycom desktop host outputs|launch|cleanup ...

Use 'cycom call <tool> [json]' for any MCP tool not covered here.`

func cmdDesktop(s *sctx, a []string) error {
	if len(a) == 0 {
		fmt.Fprintln(s.w, desktopUsage)
		return nil
	}
	sub, args := a[0], a[1:]
	switch sub {
	case "status":
		return desktopStatus(s, args)
	case "list":
		return s.show("desktop_workspace", map[string]any{"action": "list"})
	case "engines":
		return s.show("desktop_workspace", map[string]any{"action": "engines"})
	case "start":
		return desktopStart(s, args)
	case "stop":
		return desktopStop(s, args)
	case "cleanup":
		return s.show("desktop_workspace", map[string]any{"action": "cleanup"})
	case "present":
		return desktopPresent(s, args)
	case "launch":
		return desktopLaunch(s, args)
	case "capture":
		return desktopCapture(s, args)
	case "input":
		return desktopInput(s, args)
	case "test":
		return desktopTest(s, args)
	case "lease":
		return desktopLease(s, args)
	case "host":
		return desktopHost(s, args)
	default:
		return fmt.Errorf("unknown desktop subcommand %q\n\n%s", sub, desktopUsage)
	}
}

func desktopStatus(s *sctx, a []string) error {
	id := "default"
	if len(a) > 0 {
		id = a[0]
	}
	return s.show("desktop_workspace", map[string]any{"action": "status", "id": id})
}

func desktopStart(s *sctx, a []string) error {
	var id, engine, purpose string
	var width, height int
	rest, err := parseFlags("desktop start", a, func(fs *flag.FlagSet) {
		fs.StringVar(&id, "id", "default", "")
		fs.StringVar(&engine, "engine", "auto", "")
		fs.StringVar(&purpose, "purpose", "cycom cli", "")
		fs.IntVar(&width, "width", 0, "")
		fs.IntVar(&height, "height", 0, "")
	})
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return errors.New("usage: cycom desktop start [--id ID] [--engine E] [--purpose TEXT] [--width N] [--height N]")
	}
	args := map[string]any{"action": "start", "id": id, "engine": engine, "purpose": purpose}
	if width > 0 {
		args["width"] = width
	}
	if height > 0 {
		args["height"] = height
	}
	return s.show("desktop_workspace", args)
}

func desktopStop(s *sctx, a []string) error {
	id := "default"
	if len(a) > 0 {
		id = a[0]
	}
	return s.show("desktop_workspace", map[string]any{"action": "stop", "id": id})
}

func desktopPresent(s *sctx, a []string) error {
	id := "default"
	if len(a) > 0 {
		id = a[0]
	}
	return s.show("desktop_workspace", map[string]any{"action": "present", "id": id})
}

func desktopLaunch(s *sctx, a []string) error {
	var id, name, cwd string
	var wait bool
	rest, err := parseFlags("desktop launch", a, func(fs *flag.FlagSet) {
		fs.StringVar(&id, "id", "default", "")
		fs.StringVar(&name, "name", "", "")
		fs.StringVar(&cwd, "cwd", "", "")
		fs.BoolVar(&wait, "wait-window", false, "")
	})
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: cycom desktop launch [--id ID] [--name NAME] [--cwd DIR] [--wait-window] -- <cmd...>")
	}
	args := map[string]any{"action": "launch", "id": id, "command": rest}
	if name != "" {
		args["name"] = name
	}
	if cwd != "" {
		args["cwd"] = cwd
	}
	if wait {
		args["wait_window"] = true
	}
	return s.show("desktop_workspace", args)
}

func desktopCapture(s *sctx, a []string) error {
	var target, output string
	rest, err := parseFlags("desktop capture", a, func(fs *flag.FlagSet) {
		fs.StringVar(&target, "target", "auto", "")
		fs.StringVar(&output, "output", "", "")
	})
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return errors.New("usage: cycom desktop capture [--target auto|agent_workspace|current] [--output PATH]")
	}
	args := map[string]any{"target": target}
	if output != "" {
		args["output_path"] = output
	}
	m, err := s.tool("desktop_capture", args)
	if err != nil {
		return err
	}
	if s.json {
		return s.dump(m)
	}
	path := str(m, "path")
	if path != "" {
		fmt.Fprintf(s.w, "%s\n", path)
		return nil
	}
	return s.dump(m)
}

func desktopInput(s *sctx, a []string) error {
	target, a := extractFlag(a, "--target")
	if target == "" {
		target = "auto"
	}
	workspace, a := extractFlag(a, "--workspace")
	lease, a := extractFlag(a, "--lease")
	text, a := extractFlag(a, "--text")
	key, a := extractFlag(a, "--key")
	button, a := extractFlag(a, "--button")
	xFlag, a := extractFlag(a, "--x")
	yFlag, a := extractFlag(a, "--y")
	dxFlag, a := extractFlag(a, "--delta-x")
	dyFlag, a := extractFlag(a, "--delta-y")
	sxFlag, a := extractFlag(a, "--start-x")
	syFlag, a := extractFlag(a, "--start-y")
	exFlag, a := extractFlag(a, "--end-x")
	eyFlag, a := extractFlag(a, "--end-y")
	durationFlag, a := extractFlag(a, "--duration-ms")
	holdFlag, a := extractFlag(a, "--hold-ms")
	if len(a) == 0 {
		return errors.New("usage: cycom desktop input [flags] <text|key|click|mouse_move|scroll|long_press|swipe|drag> [value...]")
	}
	action := a[0]
	rest := a[1:]
	args := map[string]any{"action": action, "target": target}
	if workspace != "" {
		args["workspace_id"] = workspace
	}
	if lease != "" {
		args["lease_id"] = lease
	}
	switch action {
	case "text":
		if text == "" && len(rest) > 0 {
			text = strings.Join(rest, " ")
		}
		if text == "" {
			return errors.New("usage: cycom desktop input text <text>")
		}
		args["text"] = text
	case "key":
		if key == "" && len(rest) > 0 {
			key = rest[0]
		}
		if key == "" {
			return errors.New("usage: cycom desktop input key <key>")
		}
		args["key"] = key
	case "click":
		x, y := atoi(xFlag), atoi(yFlag)
		if xFlag == "" && yFlag == "" && len(rest) >= 2 {
			x, y = atoi(rest[0]), atoi(rest[1])
		}
		if button != "" {
			args["button"] = atoi(button)
		}
		args["x"], args["y"] = x, y
	case "mouse_move":
		x, y := atoi(xFlag), atoi(yFlag)
		if xFlag == "" && yFlag == "" && len(rest) >= 2 {
			x, y = atoi(rest[0]), atoi(rest[1])
		}
		if xFlag == "" && yFlag == "" && len(rest) < 2 {
			return errors.New("usage: cycom desktop input mouse_move X Y")
		}
		args["x"], args["y"] = x, y
	case "scroll":
		dx, dy := atoi(dxFlag), atoi(dyFlag)
		if dx == 0 && dy == 0 {
			return errors.New("scroll requires --delta-x or --delta-y")
		}
		args["delta_x"], args["delta_y"] = dx, dy
	case "long_press", "swipe", "drag":
		args["start_x"], args["start_y"] = atoi(sxFlag), atoi(syFlag)
		args["end_x"], args["end_y"] = atoi(exFlag), atoi(eyFlag)
		if durationFlag != "" {
			args["duration_ms"] = atoi(durationFlag)
		}
		if holdFlag != "" {
			args["hold_ms"] = atoi(holdFlag)
		}
	default:
		return fmt.Errorf("unsupported desktop input action %q", action)
	}
	return s.show("desktop_input", args)
}

func desktopTest(s *sctx, a []string) error {
	if len(a) == 0 {
		return errors.New("usage: cycom desktop test start|status|cleanup")
	}
	sub, args := a[0], a[1:]
	switch sub {
	case "start":
		var id, name, purpose string
		var seconds int
		present, allowHost := true, true
		rest, err := parseFlags("desktop test start", args, func(fs *flag.FlagSet) {
			fs.StringVar(&id, "id", "", "")
			fs.StringVar(&name, "name", "", "")
			fs.StringVar(&purpose, "purpose", "cycom cli app test", "")
			fs.IntVar(&seconds, "seconds", 0, "")
			fs.BoolVar(&present, "present", true, "")
			fs.BoolVar(&allowHost, "allow-host", true, "")
		})
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			return errors.New("usage: cycom desktop test start [flags] -- <cmd...>")
		}
		m := map[string]any{"action": "start", "command": rest, "purpose": purpose, "present": present, "allow_host": allowHost}
		if id != "" {
			m["id"] = id
		}
		if name != "" {
			m["name"] = name
		}
		if seconds > 0 {
			m["seconds"] = seconds
		}
		return s.show("desktop_app_test", m)
	case "status":
		return s.show("desktop_app_test", map[string]any{"action": "status"})
	case "cleanup":
		m := map[string]any{"action": "cleanup"}
		if len(args) > 0 {
			m["session_id"] = args[0]
		}
		return s.show("desktop_app_test", m)
	default:
		return fmt.Errorf("unknown desktop test subcommand %q", sub)
	}
}

func desktopLease(s *sctx, a []string) error {
	if len(a) == 0 {
		return errors.New("usage: cycom desktop lease request|status|release")
	}
	sub, args := a[0], a[1:]
	switch sub {
	case "request":
		var app, purpose string
		var seconds int
		rest, err := parseFlags("desktop lease request", args, func(fs *flag.FlagSet) {
			fs.StringVar(&app, "app", "", "")
			fs.StringVar(&purpose, "purpose", "cycom cli host test", "")
			fs.IntVar(&seconds, "seconds", 0, "")
		})
		if err != nil {
			return err
		}
		if len(rest) > 0 {
			return errors.New("usage: cycom desktop lease request [--app APP] [--purpose TEXT] [--seconds N]")
		}
		m := map[string]any{"action": "request", "app": app, "purpose": purpose}
		if seconds > 0 {
			m["seconds"] = seconds
		}
		return s.show("desktop_host_lease", m)
	case "status", "release":
		if len(args) == 0 {
			return fmt.Errorf("usage: cycom desktop lease %s <lease_id>", sub)
		}
		return s.show("desktop_host_lease", map[string]any{"action": sub, "lease_id": args[0]})
	default:
		return fmt.Errorf("unknown desktop lease subcommand %q", sub)
	}
}

func desktopHost(s *sctx, a []string) error {
	if len(a) == 0 {
		return errors.New("usage: cycom desktop host outputs|launch|cleanup")
	}
	sub, args := a[0], a[1:]
	switch sub {
	case "outputs":
		return s.show("desktop_host_outputs", nil)
	case "launch":
		if len(args) == 0 {
			return errors.New("usage: cycom desktop host launch <lease_id> [--name NAME] [--cwd DIR] -- <cmd...>")
		}
		lease := args[0]
		var name, cwd string
		rest, err := parseFlags("desktop host launch", args[1:], func(fs *flag.FlagSet) {
			fs.StringVar(&name, "name", "", "")
			fs.StringVar(&cwd, "cwd", "", "")
		})
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			return errors.New("usage: cycom desktop host launch <lease_id> [--name NAME] [--cwd DIR] -- <cmd...>")
		}
		m := map[string]any{"lease_id": lease, "command": rest}
		if name != "" {
			m["name"] = name
		}
		if cwd != "" {
			m["cwd"] = cwd
		}
		return s.show("desktop_host_launch", m)
	case "cleanup":
		m := map[string]any{}
		if len(args) > 0 {
			m["lease_id"] = args[0]
		}
		return s.show("desktop_host_cleanup", m)
	default:
		return fmt.Errorf("unknown desktop host subcommand %q", sub)
	}
}
