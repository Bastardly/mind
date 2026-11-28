package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const serviceName = "mind.service"

// serviceUnit renders a systemd user unit that runs `mind serve` from the config's directory,
// so relative paths in mind.toml (./data, ./agents) keep pointing at the same place.
func serviceUnit(bin, cfgPath string) string {
	return fmt.Sprintf(`# Installed by "mind service install". Remove with "mind service uninstall".
[Unit]
Description=mind: shared memory for you and your AI agents
After=network.target

[Service]
Type=simple
WorkingDirectory=%s
ExecStart=%s -config %s serve
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, systemdQuote(filepath.Dir(cfgPath)), systemdQuote(bin), systemdQuote(cfgPath))
}

// systemdQuote quotes a path for a unit file when it contains spaces or quotes.
func systemdQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func unitPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "systemd", "user", serviceName), nil
}

func systemctl(args ...string) error {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func serviceCmd(cfgPath string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: mind service install|uninstall|print")
	}
	if runtime.GOOS != "linux" {
		return errors.New("mind service uses systemd and only works on Linux; run `mind serve` another way on this OS")
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if bin, err = filepath.EvalSymlinks(bin); err != nil {
		return err
	}
	absCfg, err := filepath.Abs(cfgPath)
	if err != nil {
		return err
	}
	path, err := unitPath()
	if err != nil {
		return err
	}
	switch args[0] {
	case "print":
		fmt.Printf("# would be written to %s\n%s", path, serviceUnit(bin, absCfg))
		return nil
	case "install":
		if _, err := os.Stat(absCfg); err != nil {
			return fmt.Errorf("config %s not found; run from the mind directory or pass -config", absCfg)
		}
		if strings.Contains(bin, os.TempDir()) || strings.Contains(bin, "go-build") {
			return errors.New("refusing to install a temporary `go run` binary; build it first: go build -o mind ./cmd/mind")
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(serviceUnit(bin, absCfg)), 0o644); err != nil {
			return err
		}
		if err := systemctl("daemon-reload"); err != nil {
			return err
		}
		if err := systemctl("enable", "--now", serviceName); err != nil {
			return err
		}
		fmt.Printf(`
Installed %[1]s. mind now starts when you log in and restarts if it crashes.

  status:   %[2]s status
  logs:     %[2]s logs
  stop:     %[2]s stop       (start again: %[2]s start)
  restart:  %[2]s restart    (after rebuilding: go build -o mind ./cmd/mind)
  remove:   %[2]s service uninstall

If a terminal is still running "mind serve", stop it: two servers can't share port 5179.
`, path, bin)
		return nil
	case "uninstall":
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return errors.New("mind service is not installed")
		}
		if err := systemctl("disable", "--now", serviceName); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		if err := systemctl("daemon-reload"); err != nil {
			return err
		}
		fmt.Println("Removed", path, "- run `mind serve` yourself from now on.")
		return nil
	}
	return fmt.Errorf("unknown service command %q (install, uninstall, print)", args[0])
}

// controlCmd handles `mind start|stop|restart|status|logs` for the installed service.
func controlCmd(action string) error {
	if runtime.GOOS != "linux" {
		return errors.New("start/stop/status manage the systemd service and only work on Linux")
	}
	path, err := unitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the mind service isn't installed. Run `mind service install`, or run `mind serve` in a terminal and stop it with Ctrl+C")
	}
	switch action {
	case "start", "restart":
		if err := systemctl(action, serviceName); err != nil {
			return err
		}
		fmt.Printf("mind %sed.\n", action) // started / restarted
		return nil
	case "stop":
		if err := systemctl("stop", serviceName); err != nil {
			return err
		}
		fmt.Println("mind stopped. It starts again at your next login, or with `mind start`.\nTo stop it from starting at login: `mind service uninstall`.")
		return nil
	case "status":
		// systemctl status exits non-zero when the service is stopped; that's not an error here.
		systemctl("status", "--no-pager", serviceName)
		return nil
	case "logs":
		cmd := exec.Command("journalctl", "--user", "-u", serviceName, "-n", "50", "-f")
		cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
		return cmd.Run()
	}
	return fmt.Errorf("unknown command %q", action)
}
