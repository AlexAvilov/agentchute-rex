//go:build !darwin

package chute

import (
	"os"
	"strconv"
	"strings"
)

func readProcess(pid int, wantGrokHome bool) launchInfo {
	dir := "/proc/" + strconv.Itoa(pid)
	var info launchInfo
	info.executable, _ = os.Readlink(dir + "/exe")
	if raw, err := os.ReadFile(dir + "/cmdline"); err == nil && len(raw) > 0 {
		info.args = strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	}
	if wantGrokHome {
		if raw, err := os.ReadFile(dir + "/environ"); err == nil {
			info.grokHome = findGrokHome(raw)
			clear(raw)
		}
	}
	return info
}
