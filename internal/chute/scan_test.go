package chute

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *fixture) scan(want string) {
	f.t.Helper()
	if got := f.run("", "scan", "--json"); got != want+"\n" {
		f.t.Fatalf("scan got %q, want %q", got, want)
	}
}

func TestCuesAndWho(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "private", "--ask")
	f.now = f.now.Add(3*time.Second - time.Nanosecond)
	f.scan("[]")
	f.run("", "cued", b)
	f.now = f.now.Add(time.Nanosecond)
	for i := 0; i < 3; i++ {
		f.scan(fmt.Sprintf(`[{"pane":"block:b","new":1,"overdue":0,"cues":%d}]`, i))
		f.run("", "cued", b)
	}
	f.scan("[]")
	contains(t, f.run(a, "who"), "codex-2 block:b  not answering  1 new  0 overdue")
	for _, state := range []string{"blocked", "working"} {
		f.r.states[b] = state
		contains(t, f.run(a, "who"), "block:b  "+state+"  1 new")
	}
	f.r.states[b] = "error"
	contains(t, f.run(a, "who"), "block:b  error, needs a person")
	f.r.states[b] = "blocked"
	f.run(a, "nudge", b)
	const one = `[{"pane":"block:b","new":1,"overdue":0,"cues":0}]`
	f.scan(one)
	f.run("", "cued", b)
	f.send(a, b, "another")
	f.scan(one)
	f.run("", "cued", b)
	contains(t, f.run(b, "check"), "private", "another")
	f.run("", "cued", b)
	f.scan("[]")
	contains(t, f.run(a, "who"), "block:b  blocked  0 new")
	var m member
	if err := load(filepath.Join(f.team, folder, "team", b), &m); err != nil || m.Cues != 0 {
		t.Fatal(m.Cues, err)
	}
}

func TestNewProcessResetsCues(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "waiting")
	f.now = f.now.Add(3 * time.Second)
	for range cueLimit {
		f.run("", "cued", b)
	}
	f.run(b, "join", "reader")
	f.scan("[]")
	f.r.agents[b] = Agent{Program: "codex", PID: 1000001, Dir: f.team}
	f.run("", "adopt", b)
	f.scan(`[{"pane":"block:b","new":1,"overdue":0,"cues":0}]`)
	contains(t, f.run("", "ready", b), "1000001")
	contains(t, f.run(a, "who"), "reader "+b+"  idle  1 new")
}

func TestRereadResetsCues(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	old := f.send(a, b, "old")
	f.run(b, "check")
	newID := f.send(a, b, "new")
	f.now = f.now.Add(3 * time.Second)
	for range cueLimit {
		f.run("", "cued", b)
	}
	contains(t, f.run(b, "check", old), "old")
	f.scan(`[{"pane":"block:b","new":1,"overdue":0,"cues":0}]`)
	contains(t, f.run(b, "check", newID), newID)
	contains(t, f.run(a, "who"), "block:b  idle  0 new")
}

func TestReadyRechecksIdentityAndMail(t *testing.T) {
	f := newFixture(t)
	agent := Agent{Program: "codex", PID: 1000001, Dir: f.team}
	f.r.agents[a] = agent
	ready := func(pid int) {
		t.Helper()
		if got := f.run("", "ready", a); got != fmt.Sprintln(pid) {
			t.Fatalf("ready %q, want %d", got, pid)
		}
	}
	f.fail(a, "wake script", "ready", b)
	ready(0)
	f.join(a, b)
	f.send(b, a, "read me")
	ready(0)
	f.now = f.now.Add(3 * time.Second)
	ready(agent.PID)
	f.r.agents[a] = Agent{Program: "grok", PID: agent.PID, Dir: f.team}
	ready(0)
	agent.PID++
	f.r.agents[a] = agent
	ready(0)
	f.run("", "adopt", a)
	ready(agent.PID)
	f.run(a, "check")
	ready(0)
	f.send(b, a, "more")
	f.now = f.now.Add(3 * time.Second)
	for range cueLimit {
		ready(agent.PID)
		f.run("", "cued", a)
	}
	ready(0)
	f.send(b, a, "again")
	ready(agent.PID)
	f.run(a, "leave")
	ready(0)
}

func TestCheckAnswersOverdueReminders(t *testing.T) {
	f := newFixture(t)
	f.r.agents[a] = Agent{Program: "grok", PID: 1000001, Dir: f.team}
	f.join(a, b)
	for range cueLimit + 1 {
		id := f.send(a, b, "question", "--reply-by", "1m")
		f.run(b, "check")
		f.now = f.now.Add(time.Minute)
		if got := f.run("", "ready", a); got != "1000001\n" {
			t.Fatal(got)
		}
		f.run("", "cued", a)
		contains(t, f.run(a, "check"), "No new mail.", id)
		f.scan("[]")
	}
	contains(t, f.run(b, "who"), "block:a  idle  0 new  4 overdue")
}

func TestOneReminderPerOverdueBatch(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	first := f.send(a, b, "one", "--reply-by", "1m")
	second := f.send(a, c, "two", "--reply-by", "1m")
	third := f.send(a, b, "three", "--reply-by", "2m")
	f.send(a, b, "no deadline", "--ask")
	f.run(b, "check")
	f.run(c, "check")
	f.send(b, a, "unrelated")
	f.run(a, "check")
	f.now = f.now.Add(time.Minute - time.Nanosecond)
	f.scan("[]")
	f.now = f.now.Add(time.Nanosecond)
	f.scan(`[{"pane":"block:a","new":0,"overdue":2,"cues":0}]`)
	f.run("", "cued", a)
	f.scan("[]")
	contains(t, f.run(b, "who"), "block:a  idle  0 new  2 overdue")
	got := f.run(a, "check")
	contains(t, got, "No new mail.", "Overdue replies:", first, second)
	if strings.Contains(got, third) {
		t.Fatal(got)
	}
	f.scan("[]")
	f.now = f.now.Add(time.Minute)
	f.scan(`[{"pane":"block:a","new":0,"overdue":1,"cues":0}]`)
	f.run(b, "send", "--reply-to", third, "--body", "answered")
	f.scan("[]")
	contains(t, f.run(a, "check"), "answered")
	contains(t, f.run(a, "who"), "block:a  idle  0 new  2 overdue")
}

func TestExpiryCountsFromSendEvenAfterLastMemberLeaves(t *testing.T) {
	f := newFixture(t)
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.app("", io.Discard).setup(other); err != nil {
		t.Fatal(err)
	}
	f.r.agents[b] = Agent{Program: "grok", Dir: other}
	f.join(a, b)
	shown := f.send(a, b, "seen", "--reply-by", "1h")
	unread := f.send(a, b, "unseen")
	f.now = f.now.Add(7*24*time.Hour - time.Second)
	contains(t, f.run(b, "check", shown), "seen")
	contains(t, f.run(b, "check", shown), "seen")
	f.run(b, "leave")
	f.r.agents[b] = Agent{Program: "grok", Dir: f.team}
	f.run(b, "join", "grok")
	f.scan(`[{"pane":"block:a","new":0,"overdue":1,"cues":0}]`)
	contains(t, f.run(a, "check"), shown)
	f.now = f.now.Add(time.Second)
	f.scan("[]")
	for _, id := range []string{shown, unread} {
		if _, err := os.Stat(filepath.Join(other, folder, "mail", b, id)); !os.IsNotExist(err) {
			t.Fatal(id, err)
		}
	}
	if paths := read(t, filepath.Join(f.home, "teams.json")); !strings.Contains(paths, other) {
		t.Fatal(paths)
	}
	contains(t, f.run(a, "who"), a, b)
	if got := f.run(a, "check"); strings.Contains(got, shown) {
		t.Fatal(got)
	}
}

func TestDropOnlyAfterTwoGoodScans(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "mail")
	f.now = f.now.Add(3 * time.Second)
	file := filepath.Join(f.team, folder, "team", b)
	ptr := filepath.Join(f.home, "panes", b)
	saved := f.r.windows
	f.r.windows = nil
	f.scan("[]")
	f.scan("[]")
	f.r.windows = saved
	delete(saved, b)
	f.scan("[]")
	f.now = f.now.Add(59 * time.Millisecond)
	f.scan("[]") // An overdue timer tick runs immediately after a slow scan.
	f.r.failed = true
	f.fail("", "disconnected", "scan", "--json")
	f.r.failed = false
	read(t, file)
	read(t, ptr)
	saved[b] = "new window"
	f.scan(`[{"pane":"block:b","new":1,"overdue":0,"cues":0}]`)
	delete(saved, b)
	f.now = f.now.Add(5 * time.Second)
	f.run(a, "who")
	f.scan("[]")
	f.now = f.now.Add(3*time.Second - time.Nanosecond)
	f.scan("[]")
	read(t, file)
	read(t, ptr)
	f.now = f.now.Add(time.Nanosecond)
	f.scan("[]")
	for _, path := range []string{file, ptr} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal(path, err)
		}
	}
}

func TestOnlyWakeStartsTheFirstScript(t *testing.T) {
	f := newFixture(t)
	f.join(b)
	app := f.app(a, io.Discard)
	starts := 0
	app.Wake = func(home, program string, replace bool, args ...string) error {
		starts++
		if home != f.home || !filepath.IsAbs(program) || !replace || len(args) != 0 {
			t.Fatal(home, program, args)
		}
		return fmt.Errorf("startup failed")
	}
	for _, cmd := range []string{"join", "send --to block:b --body hi"} {
		if err := app.Run(strings.Fields(cmd)...); err != nil || starts != 0 {
			t.Fatal(cmd, err, starts)
		}
	}
	app.Pane, app.Rex = "", nil
	if err := app.Run("wake", "extra"); err == nil || starts != 0 {
		t.Fatal(err, starts)
	}
	if err := app.Run("wake"); err == nil || err.Error() != "startup failed" || starts != 1 {
		t.Fatal(err, starts)
	}
}

func TestJoinAndSendRestartWake(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.home, "wake.lua"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.join(b)
	app := f.app(a, io.Discard)
	starts := 0
	app.Wake = func(home, program string, replace bool, args ...string) error {
		if home != f.home || !filepath.IsAbs(program) || replace {
			t.Fatal(home, program)
		}
		starts++
		return fmt.Errorf("unavailable")
	}
	for _, step := range []struct {
		cmd   string
		count int
	}{
		{"join", 1},
		{"send --to block:b --body hi", 2},
		{"check", 2},
		{"leave", 2},
	} {
		if err := app.Run(strings.Fields(step.cmd)...); err != nil || starts != step.count {
			t.Fatal(step, err, starts)
		}
	}
	contains(t, f.run(b, "check"), "hi")
}

func TestScanSkipsReadOnlyTeam(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	other := t.TempDir()
	if err := f.app("", io.Discard).setup(other); err != nil {
		t.Fatal(err)
	}
	f.r.agents[c] = Agent{Program: "codex", Dir: other}
	f.join(c)
	f.send(a, b, "healthy")
	f.now = f.now.Add(4 * time.Second)
	dir := filepath.Join(other, folder, "team")
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	delete(f.r.windows, c)
	for range 2 {
		f.scan(`[{"pane":"block:b","new":1,"overdue":0,"cues":0}]`)
		f.now = f.now.Add(5 * time.Second)
	}
}

func TestFailedCheckKeepsCueLimit(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "waiting")
	f.now = f.now.Add(3 * time.Second)
	for range cueLimit {
		f.run("", "cued", b)
	}
	f.fail(b, "unknown", "check", "no-such-id")
	f.scan("[]")
	if err := f.app(b, brokenWriter{}).Run("check"); err != io.ErrShortWrite {
		t.Fatal(err)
	}
	f.scan("[]")
	contains(t, f.run(b, "check"), "waiting")
}

func TestNewMailAfterFailedCueReset(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "initial")
	f.now = f.now.Add(3 * time.Second)
	for range cueLimit {
		f.run("", "cued", b)
	}
	f.scan("[]")
	dir := filepath.Join(f.team, folder, "team")
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	// The send can have the same timestamp as the last cue.
	f.send(a, b, "later")
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(4 * time.Second)
	f.scan(`[{"pane":"block:b","new":2,"overdue":0,"cues":0}]`)
	contains(t, f.run(b, "check"), "later")
	contains(t, f.run(a, "who"), b+"  idle  0 new")
	// Replaying the recovered reset must never cancel a newer cue.
	f.send(a, b, "next")
	f.now = f.now.Add(3 * time.Second)
	for range cueLimit {
		f.run("", "cued", b)
	}
	f.scan("[]")
}

func TestScanWarningsStayStable(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	for _, p := range []string{a, b} {
		delete(f.r.windows, p)
	}
	dir := filepath.Join(f.team, folder, "team")
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	var first string
	for range 10 {
		var warnings bytes.Buffer
		app := f.app("", io.Discard)
		app.Err = &warnings
		if err := app.Run("scan"); err != nil {
			t.Fatal(err)
		}
		got := warnings.String()
		contains(t, got, dir, "permission denied", a, b)
		if strings.Contains(got, ".tmp-") || (first != "" && got != first) {
			t.Fatalf("unstable warnings %q, %q", first, got)
		}
		first = got
	}
}

func TestWhoShowsAgentChanged(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	front := f.r.agents[b]
	front.PID = 10241024
	f.r.agents[b] = front
	for _, state := range []string{"idle", "done"} {
		f.r.states[b] = state
		contains(t, f.run(a, "who"), b+"  agent changed  ")
	}
	f.run("", "adopt", b)
	contains(t, f.run(a, "who"), b+"  done  ")
}

func TestScanRetriesGoneMemberRemoval(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	delete(f.r.windows, b)
	f.scan("[]")
	f.now = f.now.Add(4 * time.Second)
	dir := filepath.Join(f.team, folder, "team")
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	f.scan("[]")
	if _, err := os.Stat(filepath.Join(dir, b)); err != nil {
		t.Fatalf("expected failed removal: %v", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f.scan("[]")
	for _, path := range []string{filepath.Join(dir, b), filepath.Join(f.home, "panes", b)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("still present after repair: %s (%v)", path, err)
		}
	}
}
