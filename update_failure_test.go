//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Design line 113: one team folder that cannot be written is a failure, and
// the other folder, rex.lua and the wake hand-over still happen. A second
// run, with that folder still unwritable, ends instead of waiting on it.
func TestUpdateUnwritableTeam(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("run this as an ordinary user")
	}
	l := buildUpdatePair(t).lab(t)
	kept := l.team("one")
	blocked := l.team("two")
	l.check(os.Chmod(blocked, 0o555))
	t.Cleanup(func() { os.Chmod(blocked, 0o755) })
	l.start("wake").exit()

	r := l.start("update")
	r.expect(question)
	if !strings.Contains(r.output(), blocked) {
		t.Fatal("the plan left out the folder that cannot be written")
	}
	r.send("yes\n")
	r.expect("cannot write AGENTS.md")
	if code := r.exit(); code == 0 || !strings.Contains(r.output(), isNew) || strings.Contains(r.output(), "Skipped \"") {
		t.Fatalf("exit %d\n%s", code, r.output())
	}
	if text := readTeam(t, kept); strings.Contains(text, olderLine) {
		t.Fatal("the writable team folder was not refreshed")
	}
	if text := readTeam(t, blocked); !strings.Contains(text, olderLine) {
		t.Fatal("the folder that cannot be written was changed")
	}
	if rules := l.readHome("rex.lua"); rules == "" || strings.Contains(rules, olderRule) || !strings.Contains(rules, l.target) {
		t.Fatalf("rex.lua: %.200q", rules)
	}
	if !l.holds(l.pair.new) {
		t.Fatal("the program was not replaced")
	}
	l.until("the new wake script", func() bool { return len(l.wakes()) == 3 })
	if l.locked() {
		t.Fatal("the program folder stayed locked")
	}

	asked := len(l.requests())
	began := time.Now()
	again := l.start("update")
	again.expect(finish)
	again.send("yes\n")
	again.expect("cannot write AGENTS.md")
	if code := again.exit(); code == 0 || time.Since(began) > 20*time.Second {
		t.Fatalf("second run: exit %d after %s", code, time.Since(began))
	}
	if text := readTeam(t, blocked); !strings.Contains(text, olderLine) || l.locked() {
		t.Fatal("the second run hung or wrote the folder")
	}
	for _, line := range l.requests()[asked:] {
		if strings.Contains(line, ".tar.gz") {
			t.Errorf("the second run downloaded %s", line)
		}
	}
}

// Design line 121: a failure after the rename is non-zero, names the full
// path, and a later run repairs the files without replacing the program.
func TestUpdateRepair(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("run this as an ordinary user")
	}
	l := buildUpdatePair(t).lab(t)
	team := l.team("one")
	l.check(os.Chmod(team, 0o555))
	t.Cleanup(func() { os.Chmod(team, 0o755) })

	r := l.start("update")
	r.expect(question)
	r.send("yes\n")
	r.expect("Run " + l.target + " update again")
	if code := r.exit(); code == 0 || !strings.Contains(r.output(), isNew) || !strings.Contains(r.output(), "updating the team files failed") {
		t.Fatalf("exit %d\n%s", code, r.output())
	}
	if !l.holds(l.pair.new) {
		t.Fatal("the program was not replaced")
	}
	if text := readTeam(t, team); !strings.Contains(text, olderLine) {
		t.Fatal("the failed refresh changed the team folder")
	}
	installed := l.file()
	l.check(os.Chmod(team, 0o755))

	asked := len(l.requests())
	if code := l.start("update").answer(finish); code != 0 {
		t.Fatalf("repair: exit %d", code)
	}
	if text := readTeam(t, team); strings.Contains(text, olderLine) {
		t.Fatal("the repair left the old instructions")
	}
	if !os.SameFile(installed, l.file()) || strings.Contains(l.runs[len(l.runs)-1].output(), "Program is now") {
		t.Fatal("the repair replaced the program")
	}
	for _, line := range l.requests()[asked:] {
		if strings.Contains(line, ".tar.gz") {
			t.Errorf("the repair downloaded %s", line)
		}
	}
	l.alone()
}

// Design line 115: the program is replaced between the check and the rename,
// so the rename does not happen.
func TestUpdateTargetChanged(t *testing.T) {
	l := buildUpdatePair(t).lab(t)
	l.team("one")
	l.stopAt("asset")
	r := l.start("update")
	r.expect(question)
	r.send("yes\n")
	l.reached("asset")
	marker := []byte("swapped program\n")
	swapped := filepath.Join(l.dir, "swapped")
	l.check(os.WriteFile(swapped, marker, 0o755))
	l.copy(swapped, l.target)
	l.goOn("asset")
	r.expect("the program " + strconv.Quote(l.target) + " changed")
	if code := r.exit(); code == 0 || strings.Contains(r.output(), "Program is now") {
		t.Fatalf("exit %d\n%s", code, r.output())
	}
	if got, err := os.ReadFile(l.target); err != nil || !bytes.Equal(got, marker) {
		t.Fatalf("the installed program is %q, %v", got, err)
	}
	l.alone()
}

// Design line 115: a second update is told at once, including while refresh
// holds the folder, and the lock can be taken again while the new wake
// script is still running.
func TestUpdateLock(t *testing.T) {
	pair := buildUpdatePair(t)
	t.Run("before exec", func(t *testing.T) {
		l := pair.lab(t)
		l.team("one")
		r := l.start("update")
		r.expect(question)
		other := l.start("update")
		other.expect("Another update is running.")
		if code := other.exit(); code == 0 {
			t.Fatal("the second update ran")
		}
		r.send("yes\n")
		if code := r.exit(); code != 0 || !l.holds(pair.new) {
			t.Fatalf("the first update: exit %d", code)
		}
		l.alone()
	})
	t.Run("during refresh", func(t *testing.T) {
		l := pair.lab(t)
		l.team("one")
		l.start("wake").exit()
		l.stopAt("refresh")
		r := l.start("update")
		r.expect(question)
		r.send("yes\n")
		l.reached("refresh")
		if !l.locked() {
			t.Fatal("refresh does not hold the program folder")
		}
		other := l.start("update")
		other.expect("Another update is running.")
		if code := other.exit(); code == 0 {
			t.Fatal("the second update ran during refresh")
		}
		l.goOn("refresh")
		if code := r.exit(); code != 0 {
			t.Fatalf("exit %d", code)
		}
		l.until("the new wake script", func() bool { return len(l.wakes()) == 3 })
		if got := l.wakes(); len(got) != 3 || got[0] != "started old" || got[2] != "started new" {
			t.Fatalf("wake scripts: %q", got)
		}
		if l.locked() {
			t.Fatal("the wake script holds the program folder")
		}
		dir, err := os.Open(filepath.Dir(l.target))
		l.check(err)
		defer dir.Close()
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("the lock is not free while wake runs: %v", err)
		}
		syscall.Flock(int(dir.Fd()), syscall.LOCK_UN)
	})
}

// Design line 116: a group-writable program folder still updates. The staged
// file is private while it is written, and the installed file keeps no write
// bit for group or others.
func TestUpdateStageMode(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	program, err := buildUpdate(oldVersion, map[string]string{"internal/release/stage.go": stageProbe(t)})
	l.check(err)
	data, err := os.ReadFile(program)
	l.check(err)
	if !bytes.Contains(data, []byte("while written")) {
		t.Fatal("the build has no check of the staged file")
	}
	l.install(program)
	l.check(os.Chmod(filepath.Dir(l.target), 0o775))
	l.check(os.Chmod(l.target, 0o775))
	if code := l.start("update").answer(question); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := l.file().Mode().Perm(); got != 0o755 || !l.holds(pair.new) {
		t.Fatalf("installed mode %v", got)
	}
	l.alone()
}

// Design line 116: unpacked bytes past the bound are refused before the rename. The bound has
// room for the program alone, so it is the file beside it that goes over.
func TestUpdateExpansion(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	program, err := os.ReadFile(pair.new)
	l.check(err)
	before := installBuilt(t, l, map[string]string{"internal/release/limits.go": tightLimits(t, len(program)+1<<20)})
	l.release.files = []fixtureFile{
		{name: "README.md", body: strings.Repeat("x", 2<<20)},
		{name: "agentchute-rex", body: string(program)},
	}
	r := l.start("update")
	r.expect(question)
	r.send("yes\n")
	r.expect("larger than")
	if code := r.exit(); code == 0 || strings.Contains(r.output(), "Program is now") || !os.SameFile(before, l.file()) {
		t.Fatalf("exit %d\n%s", code, r.output())
	}
	l.alone()
	l.release.files = nil // the files of a real release stay below the same bound
	if code := l.start("update").answer(question); code != 0 || !l.holds(pair.new) {
		t.Fatalf("an ordinary release: exit %d", code)
	}
}

// Design line 116: a full disk while the list is written stops before the rename.
func TestUpdateListFull(t *testing.T) {
	l := buildUpdatePair(t).lab(t)
	before := installBuilt(t, l, map[string]string{"internal/chute/update_list.go": listFull})
	r := l.start("update")
	r.expect(question)
	r.send("yes\n")
	r.expect("cannot save the list of team folders")
	if code := r.exit(); code == 0 || strings.Contains(r.output(), "Program is now") || !os.SameFile(before, l.file()) {
		t.Fatalf("exit %d\n%s", code, r.output())
	}
	if !strings.Contains(r.output(), "no space left on device") {
		t.Fatalf("the list failure was not a full disk:\n%s", r.output())
	}
	l.alone()
}

func readTeam(t *testing.T, dir string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func (l *updateLab) readHome(name string) string {
	data, _ := os.ReadFile(filepath.Join(l.home, name))
	return string(data)
}

func installBuilt(t *testing.T, l *updateLab, replace map[string]string) os.FileInfo {
	t.Helper()
	program, err := buildUpdate(oldVersion, replace)
	l.check(err)
	l.install(program)
	return l.file()
}

func stageProbe(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("internal/release/stage.go")
	if err != nil {
		t.Fatal(err)
	}
	const needle = "\tif err := f.Chmod(mode.Perm() &^ 0o022); err != nil {\n"
	const probe = "" +
		"\tinfo, statErr := f.Stat()\n" +
		"\tif statErr != nil || info.Mode().Perm() != 0o600 {\n" +
		"\t\tmode := os.FileMode(0)\n" +
		"\t\tif info != nil {\n" +
		"\t\t\tmode = info.Mode().Perm()\n" +
		"\t\t}\n" +
		"\t\treturn Staged{}, fmt.Errorf(\"staged file is mode %v while written: %v\", mode, statErr)\n" +
		"\t}\n"
	text := string(src)
	if strings.Count(text, needle) != 1 {
		t.Fatal("stage.go has no single place to watch the staged file")
	}
	return strings.Replace(text, needle, probe+needle, 1)
}

func tightLimits(t *testing.T, unpacked int) string {
	t.Helper()
	src, err := os.ReadFile("internal/release/limits.go")
	if err != nil {
		t.Fatal(err)
	}
	const was = "\tunpacked:  128 << 20,\n"
	now := "\tunpacked:  " + strconv.Itoa(unpacked) + ",\n"
	text := string(src)
	if strings.Count(text, was) != 1 {
		t.Fatal("limits.go has no unpacked bound to lower")
	}
	return strings.Replace(text, was, now, 1)
}

const listFull = `package chute

import (
	"os"
	"syscall"
)

func writeUpdateList(f *os.File, h handoff) error {
	return syscall.ENOSPC
}
`
