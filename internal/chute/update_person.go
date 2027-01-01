package chute

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

var errUpdatePane = errors.New("Run update by itself in a shell in a Rex pane, not inside an agent, a script or tmux.")

// Rex identifies the command in front, even if its name is unknown to us.
// Mail's Caller would instead require that command to be a known agent.
func checkPerson() error {
	pane, server := os.Getenv("REX_BLOCK"), os.Getenv("REX_SERVER")
	if !paneID.MatchString(pane) || server == "" {
		return errUpdatePane
	}
	fg, _, err := (Client{Server: server}).paneProcess(pane)
	if err == nil && fg.PID <= 1 {
		err = errors.New("missing or invalid foreground process ID")
	}
	if err != nil {
		return fmt.Errorf("Rex could not say what runs in this pane: %w", err)
	}
	if fg.PID != os.Getpid() {
		return errUpdatePane
	}
	if err := checkUpdateParents(os.Getppid(), parentOf); err != nil {
		return err
	}
	return withUpdateTTY(nil)
}

// Updates also refuse versioned executables such as grok-1.0.122.
// Keep the names accepted for mail unchanged.
var agentVersion = regexp.MustCompile(`-v?[0-9]+(\.[0-9]+)*(-(macos|darwin|linux)-[a-zA-Z0-9_]+)?(\.[cm]?js)?$`)

func updateAgent(path string) string {
	return program(agentVersion.ReplaceAllString(filepath.Base(path), ""))
}

func checkUpdateParents(pid int, parent func(int) (int, string, launchInfo, error)) error {
	seen := make(map[int]bool)
	for pid != 1 {
		if pid <= 0 || seen[pid] {
			return errUpdatePane
		}
		seen[pid] = true
		next, command, info, err := parent(pid)
		if err != nil || command == "" || agentCommand(command, info.args, updateAgent) ||
			agentCommand(info.executable, info.args, updateAgent) {
			return errUpdatePane
		}
		pid = next
	}
	return nil
}
