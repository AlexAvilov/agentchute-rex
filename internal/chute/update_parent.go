package chute

import (
	"os/exec"
	"strconv"
	"strings"
)

// Keep the command intact even when a path contains spaces. ps can see a
// root-owned login process even when the kernel withholds its arguments.
func parentOf(pid int) (int, string, launchInfo, error) {
	line, err := exec.Command("/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "ppid=,comm=").Output()
	if err != nil {
		return 0, "", launchInfo{}, err
	}
	parent, command, _ := strings.Cut(strings.TrimSpace(string(line)), " ")
	next, err := strconv.Atoi(parent)
	return next, strings.TrimSpace(command), readProcess(pid, false), err
}
