package chute

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/AlexAvilov/agentchute-rex/internal/release"
	"github.com/AlexAvilov/agentchute-rex/wake"
)

func TestUpdateCommands(t *testing.T) {
	var out bytes.Buffer
	a := App{Home: filepath.Join(tempDir(t), "absent"), Out: &out, Err: &out, Version: "v0.1.3"}
	for _, name := range []string{"REX_BLOCK", "OSC7577_TOKEN", "AGENTCHUTE_REX_SERVER", "AGENTCHUTE_REX_BASE_URL", "AGENTCHUTE_REX_VERSION", "AGENTCHUTE_REX_WAITER", updateFDs} {
		t.Setenv(name, "invalid")
	}
	must(t, a.Run("help"))
	if !strings.Contains(out.String(), "  update                                      get the newest release (run it yourself in a Rex pane)") || strings.Contains(out.String(), "refresh") {
		t.Fatal(out.String())
	}
	for _, command := range []string{"update", "refresh"} {
		for _, arg := range []string{"--", "--help", "--yes", "somewhere"} {
			if err := a.Run(command, arg); err == nil || err.Error() != "usage: agentchute-rex update" {
				t.Fatal(command, arg, err)
			}
		}
	}
	if err := a.Run("refresh"); !errors.Is(err, errUpdateList) {
		t.Fatal(err)
	}
	// Two numbers alone do not mean that update installed a new program.
	// Once the program folder lock passes, even an unreadable list must
	// explain how to finish the replacement.
	target, err := installedPath()
	must(t, err)
	badList := func(program string) error {
		t.Helper()
		lock, err := lockTarget(program)
		must(t, err)
		defer lock.Close()
		fd, err := syscall.Dup(int(lock.Fd()))
		must(t, err)
		other, err := syscall.Dup(int(lock.Fd()))
		must(t, err)
		t.Setenv(updateFDs, fmt.Sprintf("%d,%d", fd, other))
		return a.Run("refresh")
	}
	if err := badList(filepath.Join(tempDir(t), "other")); err == nil || err.Error() != "the program folder changed" {
		t.Fatalf("unrelated descriptors: %v", err)
	}
	err = badList(target)
	if !errors.Is(err, errUpdateList) ||
		!strings.Contains(err.Error(), "Updated agentchute-rex to "+a.Version+", but") ||
		!strings.Contains(err.Error(), "Run "+retryPath(target)+" update again to finish") {
		t.Fatalf("inherited lock but invalid list: %v", err)
	}
	if err := a.Run("update"); !errors.Is(err, errUpdatePane) {
		t.Fatal(err)
	}
	for _, version := range []string{"dev", "", "1.2.3", "v01.0.2", "v1.2.3-beta.1"} {
		a.Version = version
		if err := a.Run("update"); err == nil || err.Error() != "This copy was built from source. Update it by building again." {
			t.Fatal(version, err)
		}
	}
	if _, err := os.Stat(a.Home); !os.IsNotExist(err) {
		t.Fatal("created a home folder")
	}
}

func TestUpdateText(t *testing.T) {
	var out bytes.Buffer
	a := App{Out: &out, Home: "/home", Version: "v1.0.0"}
	skipped := []skippedTeam{{"/missing", "no AGENTS.md", false}, {"/old\nblock", "broken AgentChute block in AGENTS.md", true}}
	inv := inventory{Approved: approvedFiles{Teams: []approvedTeam{{Path: "/team\x1b[2J"}}, Config: configRef{true, "/bin/chute"}}, Skipped: skipped}
	inv.Skipped = append(inv.Skipped, skippedTeam{"/gone", ".agentchute-rex removed", true})
	plan, ask := a.updatePlan("/bin/chute", release.Release{Tag: "v2.0.0", Owner: "new", Repo: "owner"}, inv, true)
	if ask != "Type yes to update: " || strings.Contains(plan, "\x1b") || !strings.HasSuffix(plan, "\n") || strings.Contains(plan, "wake") {
		t.Fatal(plan, ask)
	}
	for _, part := range []string{"v1.0.0 → v2.0.0", "new/owner", "/bin/chute", "/home/rex.lua", `/team\x1b[2J`, `/old\nblock`, "no AGENTS.md"} {
		if !strings.Contains(plan, part) {
			t.Error("missing", part, plan)
		}
	}
	if strings.Contains(plan, "were not updated") {
		t.Fatal("the extra explanation belongs only in the up-to-date report")
	}
	a.upToDate(inv.Skipped, true)
	const want = `Already up to date (v1.0.0).
Skipped "/old\nblock": broken AgentChute block in AGENTS.md
Skipped "/gone": .agentchute-rex removed (its AGENTS.md still has AgentChute instructions that were not updated)
` + reloadAdvice + "\n"
	if out.String() != want {
		t.Fatal(out.String())
	}
	out.Reset()
	result := fileResult{Updated: 2, Skipped: skipped}
	a.reportUpdate(handoff{Skipped: 1}, false, result, hosts{"z": {}, "a\n": {}}, wake.Absent, true)
	text := out.String()
	for _, part := range []string{"Updated 2 team folders (3 skipped, shown above)", `Remote hosts "a\n", "z" keep their own copy and instructions. List their folders`, "agentchute-rex remote HOST PANE", "--program FILE"} {
		if !strings.Contains(text, part) {
			t.Fatal(text)
		}
	}
	for _, part := range []string{"Updated agentchute-rex", "reload", "wake", "restarted"} {
		if strings.Contains(text, part) {
			t.Fatal(text)
		}
	}
	if !strings.Contains(updateFailure(a.Version, "/bin/one two", false, errors.New("full")).Error(), "Run '/bin/one two' update again") {
		t.Fatal("unquoted retry")
	}
}

func TestUpdateReportCounts(t *testing.T) {
	var out bytes.Buffer
	a := App{Out: &out}
	for _, tc := range []struct {
		updated, skipped int
		want             string
	}{
		{0, 0, "Updated 0 team folders."},
		{1, 0, "Updated 1 team folder."},
		{2, 0, "Updated 2 team folders."},
		{1, 1, "Updated 1 team folder (1 skipped, shown above)"},
	} {
		out.Reset()
		a.reportUpdate(handoff{Skipped: tc.skipped}, false, fileResult{Updated: tc.updated}, nil, wake.Absent, false)
		if out.String() != tc.want+"\n" {
			t.Errorf("got %q, want %q", out.String(), tc.want)
		}
	}
	out.Reset()
	a.reportUpdate(handoff{}, false, fileResult{Updated: 1}, hosts{"one": {}}, wake.Absent, false)
	if !strings.Contains(out.String(), `Remote host "one" keeps its own copy and instructions. List its folders with agentchute-rex remote.`) {
		t.Error(out.String())
	}
}

// update and refresh each look at the host scripts. A stale one must
// never hide a later error until after the program has been replaced.
func TestUpdateHosts(t *testing.T) {
	a := App{Home: tempDir(t)}
	paired := hosts{"a": {ID: "one"}, "b": {ID: "two"}, "c": {ID: "three"}}
	must(t, save(filepath.Join(a.Home, "hosts.json"), paired))
	for name, h := range paired {
		dir := h.dir(a.Home)
		must(t, os.Mkdir(dir, 0700))
		lock, err := tryLock(filepath.Join(dir, "wake.lock"))
		must(t, err)
		defer lock.Close()
		script := filepath.Join(dir, "wake.lua")
		if name == "a" {
			write(t, script, "old", 0600)
		} else {
			must(t, os.Mkdir(script, 0700))
		}
	}

	// Report the first error by host name and still notice the old script.
	first := filepath.Join(paired["b"].dir(a.Home), "wake.lua")
	for range 20 {
		_, dirty, err := a.updateHosts(true)
		if !dirty || err == nil || !strings.Contains(err.Error(), first) {
			t.Fatalf("dirty %t, error %v, want a stale script and an error for %s", dirty, err, first)
		}
	}
}
