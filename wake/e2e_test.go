package wake

// The wake script together with the real program, on the private Rex server.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// newTeam builds the program and makes the lab's folder a team folder.
func newTeam(t *testing.T) *lab {
	t.Helper()
	if _, err := os.Stat("../main.go"); err != nil {
		t.Skip("the program is not on this branch yet")
	}
	before := os.Environ() // the lab moves HOME and PATH, and the build needs both
	l := newLab(t)
	l.prog = filepath.Join(l.dir, "agentchute-rex")
	build := exec.Command(goPath, "build", "-o", l.prog, "..")
	build.Env = before
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	setup := exec.Command(l.prog, "init")
	setup.Dir = l.dir
	if out, err := setup.CombinedOutput(); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	return l
}

// member opens a stand-in and joins it.
func (l *lab) member(program, name string) pane {
	l.t.Helper()
	p := l.open(program)
	p.run("join " + name)
	return p
}

// program makes a stand-in that Rex sees as the given program.
func (l *lab) program(name string) string {
	l.t.Helper()
	bin := filepath.Join(l.dir, name)
	if _, err := os.Stat(bin); err != nil {
		self, _ := os.Executable()
		data, err := os.ReadFile(self)
		if err != nil {
			l.t.Fatal(err)
		}
		if err := os.WriteFile(bin, data, 0o700); err != nil {
			l.t.Fatal(err)
		}
	}
	return bin
}

// open starts a stand-in agent of the given kind, at rest.
func (l *lab) open(program string) pane {
	l.t.Helper()
	bin := l.program(program)
	p := l.pane(func(base string) []string { return []string{bin, "stand-in-agent", base} })
	p.until("the stand-in is up", func() bool { _, err := os.Stat(p.base + ".in"); return err == nil })
	app := program
	switch program {
	case "claude":
		app = "claude-code"
	case "agy":
		app = "antigravity"
	}
	p.report("app=" + app + ":state=idle")
	return p
}

// run lets the stand-in call the program, as an agent's tool shell would.
func (p pane) run(args string) string {
	p.t.Helper()
	os.Remove(p.base + ".out")
	p.ctl("run '" + p.prog + "' " + args)
	var out []byte
	p.until(args, func() bool {
		var err error
		out, err = os.ReadFile(p.base + ".out")
		return err == nil
	})
	if strings.Contains(string(out), "\nfailed: ") {
		p.t.Fatalf("%s: %s", args, out)
	}
	return string(out)
}

func (p pane) cues() int { return strings.Count(p.input(), pasted+"\r") }

var mailID = regexp.MustCompile(`[a-f0-9]{32}`)

func TestTeamNewMail(t *testing.T) {
	l := newTeam(t)
	l.startWith("0.3", "2")
	a, b := l.member("claude", "ann"), l.member("codex", "bob")
	sent := time.Now()
	a.run("send --to bob --ask --body 'please look'")
	l.until("the cue", func() bool { return b.cues() == 1 })
	if d := time.Since(sent); d < 3*time.Second {
		t.Errorf("cued after %v, mail must be 3 seconds old", d)
	}
	out := b.run("check")
	if !strings.Contains(out, "please look") {
		t.Fatalf("check printed %q", out)
	}
	b.run("send --reply-to " + mailID.FindString(out) + " --body 'looks fine'")
	l.until("the cue for the reply", func() bool { return a.cues() == 1 })
	if out := a.run("check"); !strings.Contains(out, "looks fine") {
		t.Fatalf("check printed %q", out)
	}
	time.Sleep(4 * time.Second)
	if a.cues() != 1 || b.cues() != 1 {
		t.Errorf("cued again after everything was read: %d and %d", a.cues(), b.cues())
	}
}

func TestTeamThreeCuesThenStop(t *testing.T) {
	l := newTeam(t)
	l.startWith("0.3", "1")
	a, b := l.member("claude", "ann"), l.member("codex", "bob")
	a.run("send --to bob --ask --body one")
	l.until("three cues", func() bool { return b.cues() == 3 })
	time.Sleep(5 * time.Second)
	if n := b.cues(); n != 3 {
		t.Fatalf("%d cues with nothing read, want 3", n)
	}
	if out := a.run("who"); !strings.Contains(out, "not answering") {
		t.Errorf("who does not say so: %s", out)
	}
	a.run("nudge " + b.id)
	l.until("three more after nudge", func() bool { return b.cues() == 6 })
	a.run("send --to bob --body two")
	l.until("a cue for newer mail", func() bool { return b.cues() == 7 })
}

func TestTeamOverdueAsk(t *testing.T) {
	l := newTeam(t)
	l.startWith("0.3", "1")
	a, b := l.member("claude", "ann"), l.member("codex", "bob")
	b.report("app=codex:state=working") // bob never looks
	a.run("send --to bob --reply-by 4s --body first")
	a.run("send --to bob --reply-by 4s --body second")
	time.Sleep(2 * time.Second)
	if n := a.cues(); n != 0 {
		t.Fatalf("the sender was cued %d times before the ask was due", n)
	}
	l.until("the sender is told", func() bool { return a.cues() > 0 })
	time.Sleep(4 * time.Second)
	t.Logf("%d cue(s) for two asks that came due close together", a.cues())
	if n := a.cues(); n > 2 {
		t.Errorf("%d cues, want at most one per overdue ask", n)
	}
	if out := a.run("check"); !strings.Contains(out, "Overdue") {
		t.Errorf("check does not name them: %s", out)
	}
	if n := b.cues(); n != 0 {
		t.Errorf("a working agent was cued %d times", n)
	}
}

func TestTeamCleanupAndClosedPane(t *testing.T) {
	l := newTeam(t)
	l.startWith("0.3", "60")
	a, b, c := l.member("claude", "ann"), l.member("codex", "bob"), l.member("codex", "cat")
	b.report("app=codex:state=working")
	for _, body := range []string{"old", "almost", "fresh"} {
		a.run("send --to bob --body " + body)
	}
	root := filepath.Join(l.dir, ".agentchute-rex")
	inbox := filepath.Join(root, "mail", b.id)
	files, err := os.ReadDir(inbox)
	if err != nil || len(files) != 3 {
		t.Fatalf("inbox: %v %v", files, err)
	}
	const week = 7 * 24 * time.Hour
	ages := map[any]time.Duration{"old": week + time.Minute, "almost": week - time.Hour}
	for _, f := range files {
		path := filepath.Join(inbox, f.Name())
		data, _ := os.ReadFile(path)
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		m["sent"] = time.Now().Add(-ages[m["body"]]).UTC()
		data, _ = json.Marshal(m)
		os.WriteFile(path, data, 0o600)
	}
	left := func() int { files, _ := os.ReadDir(inbox); return len(files) }
	l.until("the old mail is gone", func() bool { return left() == 2 })
	time.Sleep(time.Second)
	if n := left(); n != 2 {
		t.Errorf("%d messages left, want the two that are under 7 days", n)
	}

	member := filepath.Join(root, "team", c.id)
	if _, err := os.Stat(member); err != nil {
		t.Fatal(err)
	}
	l.rex(nil, "block", "close", c.id, "-s", c.id)
	l.until("the closed pane is dropped", func() bool { _, err := os.Stat(member); return os.IsNotExist(err) })
	if out := a.run("who"); !strings.Contains(out, "bob") || strings.Contains(out, "cat") {
		t.Errorf("who: %s", out)
	}
}

// The agent that joined is gone and something else runs in its pane, with a status that
// says an agent is at rest. Nothing may be typed there, whatever that is.
func TestTeamNoTypingAfterTheAgentIsGone(t *testing.T) {
	l := newTeam(t)
	l.startWith("0.3", "60", "all=1")
	codex, status := l.program("codex"), filepath.Join(l.dir, "status")
	os.WriteFile(status, []byte("\x1b]7501;app=codex:state=idle\x1b\\"), 0o600)
	ssh := l.program("ssh")

	agent := func(base string) string { return fmt.Sprintf("'%s' stand-in-agent '%s'", codex, base) }
	kinds := []struct {
		name string
		then string                   // typed after the agent, so that it runs once the agent has ended
		next func(base string) string // tells the agent how to go
	}{
		{"the shell", "", func(string) string { return "exit" }},
		{"tail after the agent", "; tail -f '" + status + "'", func(string) string { return "exit" }},
		{"tail in the same process", "", func(string) string { return "become exec tail -f '" + status + "'" }},
		{"ssh with an agent on the other side", "", func(base string) string {
			os.WriteFile(base+"-far.ctl", []byte("app=claude-code:state=idle\n"), 0o600)
			return "become exec '" + ssh + "' stand-in-agent '" + base + "-far'"
		}},
	}
	a := l.member("claude", "ann")
	panes := make([]pane, len(kinds))
	for i, k := range kinds {
		p := l.typed(func(base string) string { return agent(base) + k.then })
		p.until("the agent is up", func() bool { _, err := os.Stat(p.base + ".in"); return err == nil })
		p.report("app=codex:state=idle")
		p.run("join")
		panes[i] = p
	}
	pid := func(p pane) int {
		var got struct{ Foreground struct{ Pid int } }
		l.rex(&got, "block", "call", "-s", p.id, "-b", p.id, "process")
		return got.Foreground.Pid
	}
	for i, k := range kinds {
		p, before := panes[i], pid(panes[i])
		p.ctl(k.next(p.base))
		if strings.HasPrefix(k.next(p.base), "become") {
			p.until(k.name, func() bool {
				out, _ := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(before)).Output()
				name := filepath.Base(strings.TrimSpace(string(out)))
				return name == "tail" || name == "ssh"
			})
		} else {
			p.until(k.name, func() bool { return pid(p) != before })
		}
	}
	time.Sleep(time.Second)
	for i, k := range kinds {
		if got := panes[i].records(); len(got) != 1 || got[0].State != "idle" {
			t.Fatalf("%s: no agent status, so this proves nothing: %v", k.name, got)
		}
		a.run("send --to " + panes[i].id + " --body hello")
	}
	last := l.member("codex", "last")
	a.run("send --to last --body hello")
	l.until("the last agent is cued", func() bool { return last.cues() == 1 })
	time.Sleep(2 * time.Second)
	for i, k := range kinds {
		p := panes[i]
		out, err := exec.Command("rex", "--autostart=false", "-S", l.url, "capture", "-s", p.id, "-b", p.id, "--trim").Output()
		if err != nil {
			t.Fatal(err)
		}
		far, _ := os.ReadFile(p.base + "-far.in")
		if strings.Contains(string(out), "check inbox") || len(far) > 0 || p.input() != "" {
			t.Errorf("%s: typed into it: screen %q, input %q", k.name, out, far)
		}
	}
}

// The agent ends on the paste and the next one in the pane is at rest at once. It must not
// get the Enter that belonged to the first.
func TestTeamNoEnterForTheNextAgent(t *testing.T) {
	l := newTeam(t)
	l.startWith("0.3", "60", "settle=1")
	codex, grok := l.program("codex"), l.program("grok")
	p := l.typed(func(base string) string {
		os.WriteFile(base+"-next.ctl", []byte("app=grok:state=idle\n"), 0o600)
		return fmt.Sprintf("'%s' stand-in-agent '%s'; '%s' stand-in-agent '%s-next'", codex, base, grok, base)
	})
	p.until("the agent is up", func() bool { _, err := os.Stat(p.base + ".in"); return err == nil })
	p.report("app=codex:state=idle")
	p.run("join")
	p.ctl("trap exit")
	l.member("claude", "ann").run("send --to " + p.id + " --body hello")
	l.until("the paste", func() bool { return p.input() == pasted })
	l.until("the script has stopped", func() bool {
		log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
		return strings.Contains(string(log), "stopped before Enter")
	})
	time.Sleep(time.Second)
	if got, err := os.ReadFile(p.base + "-next.in"); err != nil || len(got) > 0 {
		t.Errorf("the next agent received %q %v", got, err)
	}
}

// Three agents are due in one look. While the first is cued, one of the others leaves the
// team and one reads its mail.
func TestTeamAsksAgainForEachPane(t *testing.T) {
	l := newTeam(t)
	a := l.member("claude", "ann")
	var panes []pane
	for range 3 {
		p := l.open("codex")
		p.run("join")
		a.run("send --to " + p.id + " --body hello")
		panes = append(panes, p)
	}
	for i, p := range panes {
		next, last := panes[(i+1)%3], panes[(i+2)%3]
		p.ctl(fmt.Sprintf("trap run echo \"run '%s' leave\" >> '%s.ctl'; echo \"run '%s' check\" >> '%s.ctl'",
			l.prog, next.base, l.prog, last.base))
	}
	time.Sleep(4 * time.Second) // all three are old enough for the same look
	l.startWith("0.3", "60", "settle=2")
	cues := func() (n int) {
		for _, p := range panes {
			n += p.cues()
		}
		return n
	}
	l.until("one cue", func() bool { return cues() > 0 })
	time.Sleep(3 * time.Second)
	for _, p := range panes {
		if got := p.input(); got != "" && got != pasted+"\r" {
			t.Errorf("received %q", got)
		}
	}
	if n := cues(); n != 1 {
		t.Errorf("%d cues, want one: the others had left or read their mail", n)
	}
}

// configured restarts the server with the line that starts the wake script, and with
// the PATH that a server started by the Mac app has.
func (l *lab) configured(more string) {
	l.t.Helper()
	line := `rex.exec({ "` + l.prog + `", "wake" }, { env = { PATH = "/usr/bin:/bin:/usr/sbin:/sbin" } })`
	os.WriteFile(filepath.Join(l.dir, "rex.lua"), []byte(line+"\n"+more), 0o600)
	l.stop()
	began := time.Now()
	l.serve()
	if d := time.Since(began); d > 1500*time.Millisecond {
		l.t.Errorf("the server started in %v, its config must not wait for the script", d)
	}
	l.until("Rex starts the script", func() bool { return l.scripts() == 1 })
}

func (l *lab) joined(p pane) bool {
	_, err := os.Stat(filepath.Join(l.dir, ".agentchute-rex", "team", p.id))
	return err == nil
}

// After a server restart Rex starts a trusted program again and the wake script too.
// The restored agent runs no hook here.
func TestTeamBackAfterServerRestart(t *testing.T) {
	l := newTeam(t)
	t.Setenv("PATH", l.dir+":"+os.Getenv("PATH"))
	l.configured(`rex.set("resume.trust.codex", {
		command = { "codex", "stand-in-agent", rex.match.under("` + l.dir + `") }, detect = true })`)

	a, b := l.member("claude", "ann"), l.member("codex", "bob")
	b.report("app=codex:state=working")
	a.run("send --to bob --body hello")

	os.WriteFile(b.base+".ctl", []byte("app=codex:state=idle\n"), 0o600)
	os.WriteFile(b.base, nil, 0o600) // Rex starts it again only if its path argument exists
	l.stop()
	l.until("the script ends with its server", func() bool { return l.scripts() == 0 })
	if n := b.cues(); n != 0 {
		t.Fatalf("cued %d times while working", n)
	}
	l.serve()
	l.until("the script is back", func() bool { return l.scripts() == 1 })
	l.until("the cue for the mail from before", func() bool { return b.cues() == 1 })
}

// script waits until exactly one wake script runs that is not the one before, and stays the
// only one.
func (l *lab) script(before string) string {
	l.t.Helper()
	pids := func() string {
		out, _ := exec.Command("pgrep", "-f", filepath.Join(l.home, "wake.lua")).Output()
		return strings.TrimSpace(string(out))
	}
	var now string
	l.until("one new wake script", func() bool {
		now = pids()
		log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
		return now != "" && now != before && !strings.Contains(now, "\n") && strings.HasPrefix(string(log), "watching ")
	})
	time.Sleep(time.Second)
	if later := pids(); later != now {
		l.t.Fatalf("one script ran as %s, then %q", now, later)
	}
	return now
}

// wake calls the program as Rex's config does, from a program named rex that waits for it.
func (l *lab) wake() {
	l.t.Helper()
	began := time.Now()
	l.rex(nil, "do", "-e", `local r = rex.exec({ "`+l.prog+`", "wake" }); assert(r.ok, r.stderr)`)
	if d := time.Since(began); d > time.Second {
		l.t.Errorf("Rex waited %v for the wake command", d)
	}
}

// serves checks that the script does its work: a new agent joins and is cued.
func (l *lab) serves() {
	l.t.Helper()
	a, b := l.open("claude"), l.open("codex")
	l.until("both agents join", func() bool { return l.joined(a) && l.joined(b) })
	a.run("send --to " + b.id + " --body hello")
	l.until("the cue", func() bool { return b.cues() == 1 })
	time.Sleep(time.Second)
	if n := b.cues(); n != 1 {
		l.t.Errorf("%d cues, want 1", n)
	}
}

// The next server starts at once, while the one before may still be ending.
func TestTeamQuickRestarts(t *testing.T) {
	l := newTeam(t)
	l.configured("")
	pid := l.script("")
	for range 5 {
		old := l.srv
		old.Process.Signal(os.Interrupt)
		l.srv = nil
		for l.srv == nil || l.srv.ProcessState != nil {
			l.serve()
		}
		old.Wait()
		pid = l.script(pid)
	}
	l.serves()
}

// The script of the server before is stuck and still holds the lock when the new server's
// config runs. It is not killed, and the new one starts when it is gone.
func TestTeamOldScriptStillHoldsTheLock(t *testing.T) {
	l := newTeam(t)
	l.configured("")
	pid := l.script("")
	old, _ := strconv.Atoi(pid)
	syscall.Kill(old, syscall.SIGSTOP)
	defer syscall.Kill(old, syscall.SIGCONT)
	l.stop()
	began := time.Now()
	l.serve()
	if d := time.Since(began); d > 1500*time.Millisecond {
		t.Errorf("the server started in %v, it must not wait for the old script", d)
	}
	l.until("the log says why no script runs", func() bool {
		log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
		return strings.Contains(string(log), "\nwaiting for this wake script to end")
	})
	time.Sleep(3 * time.Second)
	if n := l.scripts(); n != 1 {
		t.Errorf("%d scripts while the old one is stuck, want only that", n)
	}
	syscall.Kill(old, syscall.SIGCONT)
	l.script(pid)
	l.serves()
}

// After an update the new program's script takes the place of the one that runs, and only
// the wake command does that.
func TestTeamUpdate(t *testing.T) {
	before := os.Environ()
	l := newTeam(t)
	l.configured("")
	pid := l.script("")

	source, _ := filepath.Abs("wake.lua")
	newer, overlay := filepath.Join(l.dir, "newer.lua"), filepath.Join(l.dir, "overlay.json")
	os.WriteFile(newer, append([]byte("-- newer\n"), script...), 0o600)
	replace, _ := json.Marshal(map[string]any{"Replace": map[string]string{source: newer}})
	os.WriteFile(overlay, replace, 0o600)
	build := exec.Command(goPath, "build", "-overlay", overlay, "-o", l.prog, "..")
	build.Env = before
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	a := l.member("claude", "ann")
	a.run("send --to " + a.id + " --body hello")
	a.run("check")
	if l.script("") != pid {
		t.Fatal("join or send replaced a script that runs")
	}
	l.wake()
	l.script(pid)
	if data, _ := os.ReadFile(filepath.Join(l.home, "wake.lua")); !strings.HasPrefix(string(data), "-- newer") {
		t.Error("the script is still the old one")
	}
	l.serves()
}

// Several starts in a row or at the same moment end with one script.
func TestTeamStartsInARow(t *testing.T) {
	l := newTeam(t)
	l.configured("")
	pid := l.script("")
	l.wake()
	l.wake()
	pid = l.script(pid)
	var all sync.WaitGroup
	for range 8 {
		all.Go(l.wake)
	}
	all.Wait()
	pid = l.script(pid)
	if out, err := exec.Command(l.prog, "wake").CombinedOutput(); err != nil {
		t.Errorf("called by a person: %v %s", err, out)
	}
	l.script(pid)
	if out, _ := exec.Command("pgrep", "-f", l.prog+" wake").Output(); len(out) > 0 {
		t.Errorf("still waiting: %s", out)
	}
	l.serves()
}

// Another server with the same home folder does not take the script away.
func TestTeamScriptOfAnotherServerStays(t *testing.T) {
	l := newTeam(t)
	l.configured("")
	pid := l.script("")
	other := *l
	other.dir = filepath.Join(l.dir, "other")
	os.Mkdir(other.dir, 0o700)
	other.url = "unix://" + filepath.Join(other.dir, "s.sock")
	os.WriteFile(filepath.Join(other.dir, "rex.lua"), nil, 0o600)
	other.serve()
	defer other.stop()
	t.Setenv("AGENTCHUTE_REX_SERVER", other.url)
	other.wake()
	l.until("the log says so", func() bool {
		log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
		return strings.Contains(string(log), "so there is none for "+other.url)
	})
	time.Sleep(6 * time.Second) // more than one look
	if l.script("") != pid {
		t.Error("the script was replaced")
	}
	t.Setenv("AGENTCHUTE_REX_SERVER", l.url)
	l.serves()
}

// An agent comes back in its conversation with the options it was started with, no more
// and no fewer. The stand-ins in testdata tell Rex what the real ones do.
func TestTeamSameOptionsAfterRestart(t *testing.T) {
	l := newTeam(t)
	standIns, _ := filepath.Abs("testdata")
	codex := filepath.Join(l.dir, "codex-home", "packages/standalone/releases/one/bin")
	os.MkdirAll(codex, 0o700)
	os.Symlink(filepath.Join(standIns, "codex"), filepath.Join(codex, "codex"))
	t.Setenv("CODEX_HOME", filepath.Join(l.dir, "codex-home"))

	var config strings.Builder
	for _, file := range []string{"codex-rule.lua", "grok-rule.lua", "antigravity-rule.lua"} {
		rule, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		config.Write(rule)
	}
	for _, program := range []string{"claude", "codex", "grok", "agy"} {
		fmt.Fprintf(&config, "rex.set(\"resume.trust.%s.dir\", %q)\n", program, l.dir)
	}
	os.WriteFile(filepath.Join(l.dir, "rex.lua"), []byte(config.String()), 0o600)
	l.stop()
	l.serve()

	agents := []struct {
		command []string
		prompt  []string // what may not come back. Grok and Antigravity need one: they tell Rex when they join, in their first turn
		talk    string
		pane    pane
	}{
		{command: []string{"claude", "--dangerously-skip-permissions"}},
		{command: []string{"agy", "--dangerously-skip-permissions"}, prompt: []string{"-i", "Run it"}},
		{command: []string{"grok", "--always-approve", "--allow", "Bash(agentchute-rex *)"}, prompt: []string{"Run it"}},
		{command: []string{"grok"}, prompt: []string{"--cwd", "subdir", "-w", "branch", "Run it"}},
		{command: []string{"codex"}},
		{command: []string{"codex", "--no-daemon"}, prompt: []string{"-C", "sub dir"}},
		{command: []string{"codex"}, prompt: []string{"resume", "--last"}},
		{command: []string{"codex"}, prompt: []string{"--worktree"}},
		{command: []string{"codex", "--remote", "ws://localhost:1234", "--remote-auth-token-env", "TEST_TOKEN"}},
		{command: []string{"codex", "--cloud", "--env", "test", "--dangerously-bypass-hook-trust"}},
	}
	for i := range agents {
		a := &agents[i]
		a.pane = l.pane(func(string) []string {
			return append(append([]string{filepath.Join(standIns, a.command[0])}, a.command[1:]...), a.prompt...)
		})
	}
	for i := range agents {
		a := &agents[i]
		l.until(strings.Join(a.command, " ")+" can be reopened", func() bool {
			var got struct {
				Records []struct {
					Command         []string
					Chosen, Trusted bool
				}
			}
			l.rex(&got, "block", "call", "-s", a.pane.id, "-b", a.pane.id, "program_resume_records")
			for _, r := range got.Records {
				if r.Chosen && r.Trusted {
					a.talk = r.Command[2]
				}
			}
			return a.talk != ""
		})
	}
	l.stop()
	l.serve()
	word := map[string]string{"claude": "--resume", "codex": "resume", "grok": "--resume", "agy": "--conversation"}
	for _, a := range agents {
		var now []string // as the stand-in notes it, since ps shows no borders between words
		l.until(strings.Join(a.command, " ")+" is back", func() bool {
			var got struct{ Foreground struct{ Pid int } }
			l.rex(&got, "block", "call", "-s", a.pane.id, "-b", a.pane.id, "process")
			data, err := os.ReadFile(filepath.Join(l.home, fmt.Sprintf("argv-%d", got.Foreground.Pid)))
			return err == nil && json.Unmarshal(data, &now) == nil && slices.Contains(now, a.talk)
		})
		now[0] = filepath.Base(now[0])
		if want := append([]string{a.command[0], word[a.command[0]], a.talk}, a.command[1:]...); !slices.Equal(now, want) {
			t.Errorf("came back as %q, want %q", now, want)
		}
	}
}

// Every kind of agent joins and is cued without a hook and with nobody typing, and
// stays out once it has left.
func TestTeamEmptyAgentsJoin(t *testing.T) {
	l := newTeam(t)
	l.configured("")
	panes := map[string]pane{}
	for _, program := range []string{"claude", "codex", "agy", "grok"} {
		panes[program] = l.open(program)
	}
	for program, p := range panes {
		// Mostly at once, but the first may open while the script starts and wait for the
		// look at every pane, once a minute.
		l.within(90*time.Second, program+" is in the team", func() bool { return l.joined(p) })
	}
	for _, program := range []string{"claude", "agy", "grok"} {
		panes["codex"].run("send --to " + panes[program].id + " --body hello")
	}
	panes["claude"].run("send --to " + panes["codex"].id + " --body hello")
	for program, p := range panes {
		l.until("the cue for "+program, func() bool { return p.cues() == 1 })
	}

	// A new script knows nothing about the old one and asks for everybody again.
	gone := panes["grok"]
	gone.run("leave")
	exec.Command("pkill", "-f", filepath.Join(l.home, "wake.lua")).Run()
	l.until("the script is gone", func() bool { return l.scripts() == 0 })
	l.start()
	l.until("the private script starts again", func() bool { return l.scripts() == 1 })
	last := l.open("grok")
	l.until("the new script asks", func() bool { return l.joined(last) })
	if l.joined(gone) {
		t.Error("joined again after it left")
	}
}

// An agent that was already waiting in a folder joins once the folder becomes a team.
func TestTeamMadeAfterTheAgentStarted(t *testing.T) {
	l := newTeam(t)
	team, away := filepath.Join(l.dir, ".agentchute-rex"), filepath.Join(l.dir, "away")
	if err := os.Rename(team, away); err != nil {
		t.Fatal(err)
	}
	l.startWith("0.3", "2", "all=1")
	p := l.open("codex")
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(team); err == nil {
		t.Fatal("the agent made a team by itself")
	}
	if err := os.Rename(away, team); err != nil {
		t.Fatal(err)
	}
	l.until("the waiting agent is in the team", func() bool { return l.joined(p) })
}

// Mail that comes in during a turn is cued soon after the turn, also when a cue
// started that turn. Uses the script's own timing, and turns that end at eight
// different moments between two looks.
func TestTeamMailDuringATurn(t *testing.T) {
	l := newTeam(t)
	l.configured("")
	a := l.member("claude", "ann")
	var panes []pane
	for range 8 {
		p := l.open("codex")
		p.run("join")
		panes = append(panes, p)
		a.run("send --to " + p.id + " --body first")
	}
	for _, p := range panes {
		l.until("the first cue", func() bool { return p.cues() == 1 })
		p.report("app=codex:state=working")
		p.run("check")
		a.run("send --to " + p.id + " --body second")
	}
	time.Sleep(4 * time.Second) // the mail is old enough before any turn ends
	ended := make([]time.Time, len(panes))
	for i, p := range panes {
		p.ctl("app=codex:state=done")
		ended[i] = time.Now()
		time.Sleep(630 * time.Millisecond)
	}
	for i, p := range panes {
		l.until("the cue after the turn", func() bool { return p.cues() == 2 })
		data, err := os.Stat(p.base + ".in")
		if err != nil {
			t.Fatal(err)
		}
		wait := data.ModTime().Sub(ended[i])
		t.Logf("waited %.1f seconds", wait.Seconds())
		if wait > 20*time.Second { // the gap would make it a minute
			t.Errorf("waited %v after the turn", wait)
		}
	}
}

// join and send bring back a script that has died, but never start the first one.
func TestTeamSendBringsTheScriptBack(t *testing.T) {
	l := newTeam(t)
	a, b := l.member("claude", "ann"), l.member("codex", "bob")
	a.run("send --to bob --body one")
	time.Sleep(time.Second)
	if n := l.scripts(); n != 0 {
		t.Fatalf("%d scripts run, and nobody has started the first one", n)
	}
	l.startWith("0.3", "2")
	l.until("the cue", func() bool { return b.cues() == 1 })
	exec.Command("pkill", "-f", filepath.Join(l.home, "wake.lua")).Run()
	l.until("the script is gone", func() bool { return l.scripts() == 0 })
	a.run("send --to bob --body two")
	l.until("send starts it again", func() bool { return l.scripts() == 1 })
}

func TestUnknownPaneMessage(t *testing.T) {
	l := newTeam(t)
	t.Setenv("REX_BLOCK", "block:00000000-0000-0000-0000-000000000000")
	out, err := exec.Command(l.prog, "check").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "pane not found") || strings.Contains(string(out), "exit status") {
		t.Fatalf("missing pane: %v %s", err, out)
	}
}

func TestMissingWakeProgramRecovery(t *testing.T) {
	l := newTeam(t)
	a, b := l.member("claude", "ann"), l.member("codex", "bob")
	alias := filepath.Join(l.dir, "temporary-program")
	if err := os.Symlink(l.prog, alias); err != nil {
		t.Fatal(err)
	}
	if err := Start(l.home, alias, false, "every=0.4"); err != nil {
		t.Fatal(err)
	}
	if out := a.run("who"); strings.Contains(out, "no wake script") {
		t.Fatal(out)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	l.within(5*time.Second, "a failed scan", func() bool {
		log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
		return strings.Contains(string(log), "failed:") && strings.Contains(string(log), alias)
	})
	if l.scripts() != 1 {
		t.Fatal("one missed start stopped the script")
	}
	l.within(5*time.Second, "orphaned wake script exits", func() bool { return l.scripts() == 0 })
	if out := a.run("who"); !strings.Contains(out, "no wake script is running") {
		t.Fatal(out)
	}
	a.run("send --to bob --body test")
	l.until("send starts the script with the working executable", func() bool { return l.scripts() == 1 && b.cues() == 1 })
}

func TestGrokWorktreeRestart(t *testing.T) {
	l := newTeam(t)
	team := filepath.Join(l.dir, "team")
	home := filepath.Join(l.home, "custom-grok")
	tree := filepath.Join(home, "worktrees", "team", "branch")
	subdir := filepath.Join(tree, "subdir")
	target := filepath.Join(team, ".git", "worktrees", "branch")
	for _, dir := range []string{subdir, target, filepath.Join(team, "subdir")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+target+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "gitdir"), []byte(filepath.Join(tree, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	setup := exec.Command(l.prog, "init")
	setup.Dir = team
	if out, err := setup.CombinedOutput(); err != nil {
		t.Fatalf("team setup: %v %s", err, out)
	}
	rule, err := os.ReadFile("grok-rule.lua")
	if err != nil {
		t.Fatal(err)
	}
	l.configured(string(rule) + fmt.Sprintf("\nrex.set(\"resume.trust.grok.dir\", %q)\n", l.dir))
	// Only Grok has this setting, not the server, wake script or sender.
	peer := l.member("codex", "peer")
	grok, _ := filepath.Abs("testdata/grok")
	p := l.pane(func(string) []string {
		return []string{"/bin/sh", "-c", `set -m; cd "$1" && GROK_HOME="$2" "$3" --cwd subdir -w branch; :`, "sh", team, home, grok}
	})
	membership := filepath.Join(team, ".agentchute-rex", "team", p.id)
	var resumed int
	recorded := func() bool {
		data, _ := os.ReadFile(membership)
		var m struct {
			PID      int
			Worktree string
		}
		return json.Unmarshal(data, &m) == nil && m.Worktree == tree && (resumed == 0 || m.PID == resumed)
	}
	l.until("Grok at rest", func() bool {
		for _, r := range p.records() {
			if r.App == "grok" && r.State == "idle" {
				return true
			}
		}
		return false
	})
	if out, err := exec.Command(l.prog, "adopt", p.id).CombinedOutput(); err != nil || !recorded() {
		t.Fatalf("idle Grok worktree: %s %v", out, err)
	}
	peer.run("send --to " + p.id + " --body first")
	l.until("a trusted Grok conversation", func() bool {
		var got struct {
			Records []struct {
				Trusted, Chosen bool
				Cwd             string
			}
		}
		l.rex(&got, "block", "call", "-s", p.id, "-b", p.id, "program_resume_records")
		for _, r := range got.Records {
			if r.Trusted && r.Chosen && r.Cwd == subdir {
				return true
			}
		}
		return false
	})
	l.stop()
	l.serve()
	l.until("Grok returns to the subdirectory", func() bool {
		var got struct {
			Foreground struct {
				Cwd string
				Pid int
			}
		}
		l.rex(&got, "block", "call", "-s", p.id, "-b", p.id, "process")
		resumed = got.Foreground.Pid
		data, _ := os.ReadFile(filepath.Join(l.home, fmt.Sprintf("argv-%d", got.Foreground.Pid)))
		return got.Foreground.Cwd == subdir && strings.Contains(string(data), "--resume")
	})
	peer = l.member("codex", "sender")
	peer.run("send --to " + p.id + " --body second")
	if out, err := exec.Command(l.prog, "adopt", p.id).CombinedOutput(); err != nil || !recorded() {
		t.Fatalf("worktree after restart: %s %v", out, err)
	}
}
