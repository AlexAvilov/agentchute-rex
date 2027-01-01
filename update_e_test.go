//go:build darwin || linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestUpdateBeforeLookup(t *testing.T) {
	l := buildUpdatePair(t).lab(t)
	before := l.file()
	reject := func(r *updateRun, why string) {
		t.Helper()
		if r.exit() == 0 || !strings.Contains(r.output(), why) || !os.SameFile(before, l.file()) || len(l.requests()) != 0 {
			t.Fatalf("wanted refusal before lookup: %q", r.output())
		}
		l.alone()
	}
	const pane = "Run update by itself in a shell in a Rex pane"
	const unclear = "Rex could not say what runs in this pane"
	for _, cmd := range []string{"update", "refresh"} {
		reject(l.start(cmd, "--yes"), "usage:")
		reject(l.start(cmd, "arg"), "usage:")
	}
	reject(l.start("refresh"), "refresh needs")
	block := l.env["REX_BLOCK"]
	delete(l.env, "REX_BLOCK")
	reject(l.start("update"), pane)
	l.env["REX_BLOCK"] = block
	for _, fg := range []string{"none", "fail"} {
		l.front(fg)
		reject(l.start("update"), unclear)
	}
	l.front("2")
	reject(l.start("update"), pane)
	l.front("self")
	cmd := l.command(l.target, "update")
	in, w, err := os.Pipe()
	l.check(err)
	defer in.Close()
	_, err = w.WriteString("yes\n")
	l.check(err)
	w.Close()
	cmd.Stdin = in
	reject(l.startCommand(cmd), pane)
	reject(l.startCommand(l.command("/bin/sh", "-c", `"$1" update </dev/null & wait $!`, "sh", l.target)), pane)
	if out, err := l.command(l.target, "update").CombinedOutput(); err == nil || len(l.requests()) != 0 {
		t.Fatalf("off terminal: %v %s", err, out)
	}
	dev, err := buildUpdate("dev", nil)
	l.check(err)
	reject(l.startCommand(l.command(dev, "update")), "This copy was built from source. Update it by building again.")
	if _, err := os.Stat(l.home); !os.IsNotExist(err) {
		t.Fatal("made a home")
	}
}

func TestUpdateOneQuestion(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	before := l.file()
	// The shell consumes only the first line. The second is already waiting
	// for update before it can show its question.
	cmd := l.command("/bin/sh", "-c", `read -r gate; exec "$1" update`, "sh", l.target)
	r := l.startCommand(cmd)
	r.send("go\nyes\n")
	r.expect(question)
	r.send("y\n")
	r.exit()
	for _, answer := range []string{"yes please\n", "no\n", "\x04"} {
		r = l.start("update")
		r.expect(question)
		r.send(answer)
		r.exit()
	}
	if !os.SameFile(before, l.file()) || len(l.requests()) != 4 {
		t.Fatal("a declined plan changed the program or made another request")
	}
	const file = "internal/chute/update.go"
	src, err := os.ReadFile(file)
	l.check(err)
	short := strings.Replace(string(src), "2*time.Minute", "100*time.Millisecond", 1)
	if short == string(src) {
		t.Fatal("the production prompt timeout changed")
	}
	program, err := buildUpdate(oldVersion, map[string]string{file: short})
	l.check(err)
	l.install(program)
	before = l.file()
	r = l.start("update")
	r.expect(question)
	r.exit()
	if len(l.requests()) != 5 || !os.SameFile(before, l.file()) || !l.holds(program) {
		t.Fatal("a refusal or timeout installed the program")
	}
	for _, request := range l.requests() {
		if request != "HEAD "+github+repository+"/releases/latest" {
			t.Errorf("unexpected request %q", request)
		}
	}
	if _, err := os.Stat(l.home); !os.IsNotExist(err) {
		t.Fatal("made a home")
	}
	l.alone()
	for _, answer := range []string{"Yes\n", "YES\n"} {
		l.install(pair.old)
		before = l.file()
		r = l.start("update")
		r.expect(question)
		r.send(answer)
		if r.exit() != 0 || os.SameFile(before, l.file()) || !l.holds(pair.new) || strings.Contains(r.output(), "wake") || strings.Contains(r.output(), "config reload") {
			t.Fatalf("answer %q: %s", answer, r.output())
		}
		if _, err := os.Stat(l.home); !os.IsNotExist(err) {
			t.Fatal("made a home")
		}
		l.alone()
	}
}

func TestUpdateLocalRepair(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	team := l.team("active")
	l.install(pair.new)
	before := l.file()
	l.release.tag = "v0.1.2"
	l.env["AGENTCHUTE_REX_SERVER"] = "unix:///wrong"
	l.env["AGENTCHUTE_REX_VERSION"] = "v8.8.8"
	l.env["AGENTCHUTE_REX_BASE_URL"] = "file:///wrong"
	l.env["AGENTCHUTE_REX_UPDATE_FDS"] = "3,4"
	l.env["AGENTCHUTE_REX_WAITER"] = "stale"
	r := l.start("update")
	if code := r.answer(finish); code != 0 || strings.Contains(r.output(), updated) || !strings.Contains(r.output(), "No wake program is running; rex config reload starts it.") {
		t.Fatalf("repair: exit %d", code)
	}
	if data, err := os.ReadFile(filepath.Join(team, "AGENTS.md")); err != nil || strings.Contains(string(data), olderLine) {
		t.Fatal("old instructions", err)
	}
	l.check(os.Remove(filepath.Join(l.home, "reload-needed")))
	r = l.start("update")
	if r.exit() != 0 || !strings.Contains(r.output(), current) || strings.Contains(r.output(), "Type yes") || strings.Contains(r.output(), reloadLine) {
		t.Error("not clean")
	}
	head := "HEAD " + github + repository + "/releases/latest"
	if !slices.Equal(l.requests(), []string{head, head}) || !os.SameFile(before, l.file()) || len(l.wakes()) != 0 {
		t.Fatal("replaced, downloaded or started wake")
	}
	l.alone()
}

func TestUpdateWakeOnly(t *testing.T) {
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	l.team("active")
	if l.start("wake").exit() != 0 {
		t.Fatal("old wake")
	}
	l.install(pair.new)
	l.team("active") // current block and rules, only the running script is old
	l.check(os.Remove(filepath.Join(l.home, "reload-needed")))
	before := l.file()
	r := l.start("update")
	if r.answer(finish) != 0 || strings.Contains(r.output(), "restarted") || strings.Contains(r.output(), reloadLine) {
		t.Fatal("repair failed or wrong advice")
	}
	if !slices.Equal(l.wakes(), []string{"started old", "ended old", "started new"}) || len(l.requests()) != 1 || !os.SameFile(before, l.file()) {
		t.Fatal("wrong handover")
	}
	l.alone()
}

// A person can prepare the list manually. It still requires the pane,
// terminal and parent checks. No ordinary command offers a way to skip them.
func TestUpdateHandmadeList(t *testing.T) {
	if len(os.Args) == 6 && os.Args[2] == "--" {
		startWithList(os.Args[3], os.Args[4], os.Args[5])
		return
	}
	pair := buildUpdatePair(t)
	l := pair.lab(t)
	team := l.team("listed")
	l.install(pair.new)
	self, err := os.Executable()
	l.check(err)
	agent := filepath.Join(l.dir, "grok-1.0.122")
	l.copy(self, agent)
	run := func(parent, cmd string, pipe bool, wantOK bool) {
		t.Helper()
		c := l.command(parent, "-test.run=^TestUpdateHandmadeList$", "--", l.target, team, cmd)
		if pipe {
			in, err := os.Open(os.DevNull)
			l.check(err)
			defer in.Close()
			c.Stdin = in
		}
		r := l.startCommand(c)
		code := r.exit()
		if (code == 0) != wantOK || strings.Contains(r.output(), "Type yes") || len(l.requests()) != 0 {
			t.Fatalf("exit %d: %s", code, r.output())
		}
		if !wantOK && !strings.Contains(r.output(), "Run update by itself") {
			t.Fatal("missed person check", r.output())
		}
		data, err := os.ReadFile(filepath.Join(team, "AGENTS.md"))
		if err != nil || strings.Contains(string(data), olderLine) == wantOK {
			t.Fatal("unexpected team file", err)
		}
		l.alone()
	}
	l.front("2")
	run(self, "refresh", false, false)
	l.front("self")
	run(agent, "update", false, false)
	run(agent, "refresh", false, false)
	run(self, "refresh", true, false)
	run(self, "refresh", false, true)
}

// Called inside a private foreground shell. Its child gets exactly the
// two descriptors that the installed program would inherit across exec.
func startWithList(target, team, command string) {
	check := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	id := func(path string) map[string]any {
		var st syscall.Stat_t
		check(syscall.Stat(path, &st))
		return map[string]any{"dev": uint64(st.Dev), "ino": uint64(st.Ino)}
	}
	h := id(os.Getenv("AGENTCHUTE_REX_HOME"))
	h["exists"] = true
	folder := id(team)
	folder["path"] = team
	files := map[string]any{"home": h, "teams": []any{folder}, "config": map[string]any{"exists": true, "program": target}}
	dir, err := os.Open(filepath.Dir(target))
	check(err)
	check(syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	f, err := os.CreateTemp("", "list")
	check(err)
	check(os.Remove(f.Name()))
	check(json.NewEncoder(f).Encode(map[string]any{"format": 1, "from": oldVersion, "target": target, "files": files, "skipped": 0}))
	_, err = f.Seek(0, 0)
	check(err)
	c := exec.Command(target, command)
	c.ExtraFiles = []*os.File{dir, f}
	c.Env = append(os.Environ(), "AGENTCHUTE_REX_UPDATE_FDS=3,4")
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Stopping the foreground wait is not a failed start. A waiter that
// started before Ctrl-C or the timeout can finish after update exits.
func TestUpdatePendingWake(t *testing.T) {
	const pending = "The new wake program has not taken over yet. See ~/.agentchute-rex/wake.log; rex config reload also starts it."
	pair := buildUpdatePair(t)
	for _, why := range []string{"interrupt", "timeout", "cannot start"} {
		t.Run(why, func(t *testing.T) {
			l := pair.lab(t)
			l.team("one")
			if why == "cannot start" {
				// A held lock with an unusable log: no waiter can start.
				f, err := os.OpenFile(filepath.Join(l.home, "wake.lock"), os.O_CREATE|os.O_RDWR, 0600)
				l.check(err)
				defer f.Close()
				l.check(syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
				l.check(os.Mkdir(filepath.Join(l.home, "wake.log"), 0700))
			} else {
				if l.start("wake").exit() != 0 {
					t.Fatal("old wake")
				}
				l.stopAt("wake")
			}
			r := l.start("update")
			r.expect(question)
			r.send("yes\n")
			if why != "cannot start" {
				l.reached("wake")
				if why == "interrupt" {
					r.key(3)
				}
			}
			code := r.exit()
			text := r.output()
			if strings.Count(text, pending) != 1 || !strings.Contains(text, updated) {
				t.Fatal(text)
			}
			l.alone()
			if why == "cannot start" {
				if code == 0 || !strings.Contains(text, filepath.Join(l.home, "wake.log")) {
					t.Fatal("missing start error", code, text)
				}
				return
			}
			if code != 0 || strings.Count(text, "wake.log") != 1 || strings.Contains(text, "context canceled") {
				t.Fatal(code, text)
			}
			l.goOn("wake")
			l.until("independent takeover", func() bool { return len(l.wakes()) == 3 })
		})
	}
}
