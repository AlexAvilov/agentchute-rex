//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The lab itself: what the other tests rely on, shown with commands that are older than `update`.
func TestUpdateLab(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)

	r := l.start("version")
	if code := r.exit(); code != 0 || r.output() != "agentchute-rex "+oldVersion+"\n" {
		t.Errorf("version: exit %d, %q", code, r.output())
	}
	r = l.start("no such command")
	r.expect("usage: agentchute-rex")
	if code := r.exit(); code != 1 {
		t.Errorf("a wrong command: exit %d", code)
	}

	team := l.team("one")
	block, err := os.ReadFile(filepath.Join(team, "AGENTS.md"))
	if err != nil || !strings.Contains(string(block), olderLine) {
		t.Errorf("the old program wrote %q, %v", block, err)
	}
	if rules, err := os.ReadFile(filepath.Join(l.home, "rex.lua")); err != nil || !strings.Contains(string(rules), olderRule) {
		t.Errorf("the old program wrote rules without the older one, %v", err)
	}

	// A wake script of the old program makes room for the new one, and does not hold the
	// folder of the program.
	if code := l.start("wake").exit(); code != 0 {
		t.Errorf("wake: exit %d", code)
	}
	l.install(pair.new)
	l.stopAt("wake")
	l.reload()
	l.reached("wake")
	if got := l.wakes(); !slices.Equal(got, []string{"started old"}) {
		t.Errorf("before the hand-over: %q", got)
	}
	l.goOn("wake")
	l.until("new wake script", func() bool { return len(l.wakes()) == 3 })
	if got := l.wakes(); !slices.Equal(got, []string{"started old", "ended old", "started new"}) {
		t.Errorf("after the hand-over: %q", got)
	}
	if l.locked() {
		t.Error("the wake script holds the folder of the program")
	}
	if got := l.requests(); len(got) != 0 {
		t.Errorf("these commands asked the network: %q", got)
	}
}

// The release build has no way to the test transport: not one byte of it is in there.
func TestUpdateReleaseBuild(t *testing.T) {
	program, err := goBuild(oldVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{transportMark, "answers.json", "PTYTEST", "ptytest"} {
		if bytes.Contains(data, []byte(text)) {
			t.Errorf("the release build contains %q", text)
		}
	}
	// Without a terminal and outside Rex it refuses, whatever is set for install.sh.
	l := buildUpdatePair(t).lab(t)
	l.install(program)
	l.env["AGENTCHUTE_REX_BASE_URL"], l.env["AGENTCHUTE_REX_VERSION"] = "file://"+l.dir+"/github", newVersion
	before := l.file()
	for _, args := range [][]string{{"update"}, {"refresh"}} {
		out, err := l.command(l.target, args...).CombinedOutput()
		if _, refused := err.(*exec.ExitError); !refused {
			t.Errorf("%s without a terminal: %v, %q", args, err, out)
		}
	}
	if !os.SameFile(before, l.file()) {
		t.Error("the program was replaced")
	}
}

// Names and words the tests below share. The words are fixed in the design.
const (
	question   = "Type yes to update: "
	finish     = "Type yes to finish updating local files: "
	reloadLine = "Run: rex config reload  (Rex loads the new rules for reopening agents)"
	isNew      = "Program is now " + newVersion + " (was " + oldVersion + "). Updating the team files..."
	updated    = "Updated agentchute-rex to " + newVersion + "."
	current    = "Already up to date (" + newVersion + ")."
)

func (l *updateLab) marked() bool {
	_, err := os.Lstat(filepath.Join(l.home, "reload-needed"))
	return err == nil
}

// holds tells whether the installed program is the one built at path.
func (l *updateLab) holds(path string) bool {
	l.t.Helper()
	want, err := os.ReadFile(path)
	l.check(err)
	got, err := os.ReadFile(l.target)
	l.check(err)
	return bytes.Equal(got, want)
}

// alone checks that nothing is left beside the installed program and that its folder is free.
func (l *updateLab) alone() {
	l.t.Helper()
	files, err := os.ReadDir(filepath.Dir(l.target))
	l.check(err)
	if len(files) != 1 {
		l.t.Errorf("beside the program: %v", files)
	}
	if l.locked() {
		l.t.Error("the folder of the program is still locked")
	}
}

// answer waits for a question, types yes and returns the exit code.
func (r *updateRun) answer(question string) int {
	r.l.t.Helper()
	r.expect(question)
	r.send("yes\n")
	return r.exit()
}

func TestUpdateInstall(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	teams := []string{l.team("one"), l.team("two with a space")}
	own := "# Our own rules\n\nKeep this.\n\n"
	for _, dir := range teams {
		file := filepath.Join(dir, "AGENTS.md")
		block, err := os.ReadFile(file)
		l.check(err)
		l.check(os.WriteFile(file, append([]byte(own), block...), 0o640))
		l.check(os.Chmod(file, 0o640)) // WriteFile keeps the mode of a file that exists
	}
	l.start("wake").exit()

	r := l.start("update")
	r.expect(oldVersion + " → " + newVersion)
	r.expect(question)
	for _, text := range append(teams, l.target) {
		if !strings.Contains(r.output(), filepath.Base(text)) {
			t.Errorf("the plan does not name %s", text)
		}
	}
	if got := l.requests(); !slices.Equal(got, []string{"HEAD " + github + repository + "/releases/latest"}) {
		t.Errorf("before the answer: %q", got)
	}
	r.send("yes\n")
	r.expect(isNew)
	r.expect(updated)
	if code := r.exit(); code != 0 || !strings.Contains(r.output(), "Updated 2 team folders") || !strings.Contains(r.output(), reloadLine) {
		t.Errorf("exit %d", code)
	}
	if !l.holds(pair.new) {
		t.Error("the installed program is not the new one")
	}
	l.alone()
	for _, dir := range teams {
		text, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
		if err != nil || !strings.HasPrefix(string(text), own) || strings.Contains(string(text), olderLine) || strings.Count(string(text), "agentchute-rex begin") != 1 {
			t.Errorf("%s now holds %q, %v", dir, text, err)
		}
		info, err := os.Stat(filepath.Join(dir, "AGENTS.md"))
		l.check(err)
		if info.Mode() != 0o640 {
			t.Errorf("%s: mode %v", dir, info.Mode())
		}
	}
	rules, err := os.ReadFile(filepath.Join(l.home, "rex.lua"))
	if err != nil || strings.Contains(string(rules), olderRule) || !strings.Contains(string(rules), l.target) {
		t.Errorf("rex.lua now holds %.200q, %v", rules, err)
	}
	if got := l.wakes(); !slices.Equal(got, []string{"started old", "ended old", "started new"}) {
		t.Errorf("wake scripts: %q", got)
	}
}

// The reload line stays until Rex has started its config again, and only then goes.
func TestUpdateReloadReminder(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	l.team("one")
	if code := l.start("update").answer(question); code != 0 || !l.marked() {
		t.Fatalf("exit %d, marker %v", code, l.marked())
	}
	again := func(reminder bool) {
		t.Helper()
		asked := len(l.requests())
		r := l.start("update")
		r.expect(current)
		if code := r.exit(); code != 0 || strings.Contains(r.output(), "Type yes") || strings.Contains(r.output(), reloadLine) != reminder {
			t.Errorf("exit %d, want the reload line: %v", code, reminder)
		}
		if got := l.requests()[asked:]; len(got) != 1 {
			t.Errorf("asked %q", got)
		}
	}
	marker := filepath.Join(l.home, "reload-needed")
	age := func(by time.Duration) {
		t.Helper()
		at := time.Now().Add(by)
		l.check(os.Chtimes(marker, at, at))
	}
	again(true)
	again(true)
	age(-time.Minute)
	if code := l.start("wake").exit(); code != 0 || !l.marked() {
		t.Errorf("wake by hand: exit %d, marker %v", code, l.marked())
	}
	age(time.Minute) // written after the config was read
	l.reload()
	if !l.marked() {
		t.Error("an older start of Rex removed a newer marker")
	}
	again(true)
	age(-time.Minute)
	l.reload()
	if l.marked() {
		t.Error("the config was started again, and the marker is still there")
	}
	again(false)

	// init of a program with other rules owes a reload too. Without a change it does not.
	l.team("one")
	if l.marked() {
		t.Error("init left a marker without a change")
	}
	l.install(pair.old)
	l.team("one")
	if !l.marked() {
		t.Error("init changed the rules and left no marker")
	}
}

func TestUpdateRefreshRefuses(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	team := l.team("one")
	l.stopAt("refresh")
	r := l.start("update")
	r.expect(question)
	r.send("yes\n")
	l.reached("refresh")
	// The old program has said its last word, and the new one runs in the same process from
	// the same path.
	if !strings.Contains(r.output(), isNew) || !l.holds(pair.new) || !l.locked() {
		t.Errorf("at the exec: %q, locked %v", r.output(), l.locked())
	}
	out, err := exec.Command("/bin/ps", "-ww", "-o", "args=", "-p", strconv.Itoa(r.pid)).Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != l.target+" refresh" {
		t.Errorf("the process is now %q, %v", got, err)
	}
	if runtime.GOOS == "linux" {
		if exe, err := os.Readlink("/proc/" + strconv.Itoa(r.pid) + "/exe"); err != nil || exe != l.target {
			t.Errorf("the process runs %q, %v", exe, err)
		}
	}
	l.front("none")
	l.goOn("refresh")
	r.expect("Run " + l.target + " update again")
	if code := r.exit(); code == 0 || !strings.Contains(r.output(), newVersion) {
		t.Errorf("exit %d", code)
	}
	if text, _ := os.ReadFile(filepath.Join(team, "AGENTS.md")); !strings.Contains(string(text), olderLine) {
		t.Error("the refused refresh changed the team folder")
	}
	l.alone()
	l.front("self")
	asked := len(l.requests())
	if code := l.start("update").answer(finish); code != 0 {
		t.Errorf("second run: exit %d", code)
	}
	if text, _ := os.ReadFile(filepath.Join(team, "AGENTS.md")); strings.Contains(string(text), olderLine) {
		t.Error("the second run did not finish")
	}
	if got := l.requests()[asked:]; len(got) != 1 {
		t.Errorf("the second run asked %q", got)
	}
}

// Ctrl-C does nothing while files are written, and ends the wait for the wake program.
func TestUpdateCancelWake(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	l.team("one")
	l.start("wake").exit()
	l.stopAt("refresh")
	l.stopAt("wake")
	r := l.start("update")
	r.expect(question)
	r.send("yes\n")
	l.reached("refresh")
	r.key(3)
	l.goOn("refresh")
	l.reached("wake") // the old script was asked to end, and does not
	began := time.Now()
	r.key(3)
	r.expect("The new wake program has not taken over yet.")
	if code := r.exit(); code != 0 { // the new wake program goes on by itself
		t.Errorf("exit %d", code)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("Ctrl-C ended the wait after %s", took)
	}
	if !strings.Contains(r.output(), updated) {
		t.Error("no report")
	}
	l.alone()
	l.goOn("wake")
	l.until("new wake script", func() bool { return len(l.wakes()) == 3 })
	// Not "deaf to": what the update ignores must not pass to the script.
	if got := l.wakes(); !slices.Equal(got, []string{"started old", "ended old", "started new"}) {
		t.Errorf("wake scripts: %q", got)
	}
}

// The new program keeps the mode of the old one without write access for others, and the
// whole run works when the program was called through a link.
func TestUpdateModeAndLink(t *testing.T) {
	pair := buildUpdatePair(t)
	for _, mode := range []struct{ had, want os.FileMode }{{0o775, 0o755}, {0o700, 0o700}} {
		l := pair.lab(t)
		l.team("one")
		l.check(os.Chmod(l.target, mode.had))
		link := filepath.Join(l.dir, "user", "agentchute-rex")
		l.check(os.Symlink(l.target, link))
		if code := l.startCommand(l.command(link, "update")).answer(question); code != 0 {
			t.Errorf("mode %v: exit %d", mode.had, code)
		}
		if got := l.file().Mode(); got != mode.want || !l.holds(pair.new) {
			t.Errorf("mode %v became %v", mode.had, got)
		}
		if to, err := os.Readlink(link); err != nil || to != l.target {
			t.Errorf("the link now leads to %q, %v", to, err)
		}
		l.alone()
	}
}
