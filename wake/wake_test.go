package wake

// These tests run a private Rex server with stand-in programs. They never touch the live
// server or a real agent: only a few variables of the caller are kept, every call names the
// private socket, and the names of the agents lead to the stand-ins in testdata. Without
// `rex` on the PATH they skip.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	line   = "[agentchute] check inbox"
	pasted = "\x1b[200~" + line + "\x1b[201~"
)

// The caller's rex and go, found before a lab sets its own PATH.
var rexPath, goPath string

func TestMain(m *testing.M) {
	if len(os.Args) > 2 {
		switch os.Args[1] {
		case "stand-in-agent":
			standInAgent(os.Args[2])
			return
		case "stand-in-program":
			standInProgram(os.Args[2], os.Args[3:])
			return
		}
	}
	rexPath, _ = exec.LookPath("rex")
	goPath, _ = exec.LookPath("go")
	kept := []string{"HOME", "PATH", "USER", "LOGNAME", "LANG", "TMPDIR", "WAKE_DAY"}
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); !slices.Contains(kept, name) && !strings.HasPrefix(name, "GO") {
			os.Unsetenv(name)
		}
	}
	os.Exit(m.Run())
}

// standInAgent behaves like an agent's terminal: raw input, bracketed paste.
// Lines written to <base>.ctl are sent as status reports. "run <command>" runs a shell
// command as an agent's tool would and keeps its output in <base>.out, "exit" ends the
// program, "become <command>" replaces it with that command in the same process. "trap
// <report>", "trap run <command>" and "trap exit" do so as soon as a paste arrives. All
// input is kept in <base>.in.
func standInAgent(base string) {
	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	if err := raw.Run(); err != nil {
		panic(err)
	}
	in, err := os.OpenFile(base+".in", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	fmt.Print("\x1b[?2004h")
	report := func(s string) { fmt.Printf("\x1b]7501;%s\x1b\\", s) }
	sane := func() {
		back := exec.Command("stty", "sane")
		back.Stdin = os.Stdin
		back.Run()
	}

	traps := make(chan string, 8)
	go func() {
		seen := 0
		for ; ; time.Sleep(20 * time.Millisecond) {
			data, _ := os.ReadFile(base + ".ctl")
			lines := strings.Split(string(data), "\n")
			for ; seen < len(lines)-1; seen++ {
				switch l := lines[seen]; {
				case l == "exit":
					sane()
					os.Exit(0)
				case strings.HasPrefix(l, "chdir "):
					if err := os.Chdir(strings.TrimPrefix(l, "chdir ")); err != nil {
						panic(err)
					}
				case strings.HasPrefix(l, "become "):
					sane()
					panic(syscall.Exec("/bin/sh", []string{"sh", "-c", strings.TrimPrefix(l, "become ")}, os.Environ()))
				case strings.HasPrefix(l, "run "):
					out, err := exec.Command("/bin/sh", "-c", strings.TrimPrefix(l, "run ")).CombinedOutput()
					if err != nil {
						out = append(out, "\nfailed: "+err.Error()...)
					}
					os.WriteFile(base+".tmp", out, 0o600)
					os.Rename(base+".tmp", base+".out")
				case strings.HasPrefix(l, "trap "):
					traps <- strings.TrimPrefix(l, "trap ")
				default:
					report(l)
				}
			}
		}
	}()
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		in.Write(buf[:n])
		if strings.Contains(string(buf[:n]), "\x1b[201~") {
			select {
			case r := <-traps:
				if r == "exit" {
					os.Exit(0)
				}
				if command, ok := strings.CutPrefix(r, "become "); ok {
					panic(syscall.Exec("/bin/sh", []string{"sh", "-c", command}, os.Environ()))
				}
				if command, ok := strings.CutPrefix(r, "run "); ok {
					exec.Command("/bin/sh", "-c", command).Run()
				} else {
					report(r)
				}
			default:
			}
		}
	}
}

// standInProgram answers scan with <dir>/scan.json, says yes to every ready, and notes each
// cued and adopt call.
func standInProgram(dir string, args []string) {
	if args[0] == "look" {
		args = args[2:]
	}
	switch args[0] {
	case "scan":
		if f, err := os.OpenFile(filepath.Join(dir, "looks"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			f.WriteString(".")
			f.Close()
		}
		data, err := os.ReadFile(filepath.Join(dir, "scan.json"))
		if err != nil {
			data = []byte("[]")
		}
		os.Stdout.Write(data)
	case "ready":
		out, err := exec.Command("rex", "--autostart=false", "-S", os.Getenv("AGENTCHUTE_REX_SERVER"),
			"block", "call", "-s", args[1], "-b", args[1], "process").Output()
		var got struct{ Foreground struct{ Pid int } }
		if err != nil || json.Unmarshal(out, &got) != nil {
			os.Exit(1)
		}
		fmt.Println(got.Foreground.Pid)
	case "cued", "adopt":
		f, err := os.OpenFile(filepath.Join(dir, args[0]), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			os.Exit(1)
		}
		fmt.Fprintln(f, args[1])
		f.Close()
	}
}

type lab struct {
	hostEnv []string // only the second server in remote tests enables the fs block
	t       *testing.T
	dir     string
	home    string
	prog    string
	url     string
	srv     *exec.Cmd
	n       int
}

type pane struct {
	*lab
	id, session, base string
}

func newLab(t *testing.T) *lab {
	t.Helper()
	if rexPath == "" {
		t.Skip("rex is not installed")
	}
	// The checkout path can exceed the Unix socket limit by itself.
	root, err := os.MkdirTemp("/tmp", "ac-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{t: t, dir: dir, home: filepath.Join(dir, "home"), url: "unix://" + filepath.Join(dir, "s.sock")}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "REX_RUNTIME_DIR", "TMPDIR"} {
		t.Setenv(name, dir)
	}
	standIns, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rexPath, filepath.Join(bin, "rex")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", strings.Join([]string{standIns, bin, dir, "/usr/bin:/bin:/usr/sbin:/sbin"}, ":"))
	for _, name := range []string{"claude", "codex", "grok", "agy"} {
		if found, err := exec.LookPath(name); err != nil || filepath.Dir(found) != standIns {
			t.Fatalf("%s would be %s %v", name, found, err)
		}
	}
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("AGENTCHUTE_REX_HOME", l.home) // panes get the server's environment
	t.Setenv("REX_SERVER", l.url)
	t.Setenv("AGENTCHUTE_REX_SERVER", l.url)
	os.WriteFile(filepath.Join(dir, "rex.lua"), nil, 0o600)
	l.prog = filepath.Join(dir, "program")
	self, _ := os.Executable()
	os.WriteFile(l.prog, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' stand-in-program '%s' \"$@\"\n", self, dir)), 0o700)
	l.serve()
	t.Cleanup(func() {
		if t.Failed() {
			state, _ := exec.Command("ps", "-o", "pid=,stat=,etime=", "-p", strconv.Itoa(l.srv.Process.Pid)).Output()
			server, _ := os.ReadFile(filepath.Join(dir, "server.log"))
			lines := strings.Split(string(server), "\n")
			script, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
			t.Logf("the server's process: %s\nserver.log, the end:\n%s\nwake.log:\n%s",
				state, strings.Join(lines[max(0, len(lines)-60):], "\n"), script)
		}
		l.stop()
	})
	return l
}

func (l *lab) serve() {
	l.t.Helper()
	l.srv = exec.Command(rexPath, "server", "run", "--listen", l.url, "--state-dir", filepath.Join(l.dir, "state"),
		"--config", filepath.Join(l.dir, "rex.lua"), "--no-fs")
	if l.hostEnv != nil {
		l.srv.Args = l.srv.Args[:len(l.srv.Args)-1]
		l.srv.Env = l.hostEnv
	}
	l.srv.Dir = l.dir
	out, err := os.OpenFile(filepath.Join(l.dir, "server.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		l.t.Fatal(err)
	}
	defer out.Close()
	l.srv.Stdout, l.srv.Stderr = out, out
	if err := l.srv.Start(); err != nil {
		l.t.Fatal(err)
	}
	l.until("the private server answers", func() bool {
		out, err := exec.Command("rex", "--autostart=false", "-S", l.url, "api", "call", "server.status").Output()
		var s struct{ Pid int }
		return err == nil && json.Unmarshal(out, &s) == nil && s.Pid == l.srv.Process.Pid
	})
}

func (l *lab) stop() {
	l.srv.Process.Signal(os.Interrupt)
	l.srv.Wait()
}

func (l *lab) rex(v any, args ...string) {
	l.t.Helper()
	cmd := exec.Command("rex", append([]string{"--autostart=false", "-S", l.url}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		l.t.Fatalf("rex %v: %v %s", args, err, err.(*exec.ExitError).Stderr)
	}
	if v != nil {
		if err := json.Unmarshal(out, v); err != nil {
			l.t.Fatalf("rex %v: %v in %s", args, err, out)
		}
	}
}

// pane opens a new session with one pane that runs command.
func (l *lab) pane(command func(base string) []string) pane {
	l.t.Helper()
	l.n++
	name := fmt.Sprintf("p%d", l.n)
	base := filepath.Join(l.dir, name)
	os.WriteFile(base+".ctl", nil, 0o600)
	var made struct {
		SessionID      string `json:"session_id"`
		InitialWindows []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	l.rex(&made, append([]string{"new", name, "--cwd", l.dir, "--shell=none", "--json", "--"}, command(base)...)...)
	return pane{l, made.InitialWindows[0].BlockIDs[0], made.SessionID, base}
}

// agent opens a stand-in agent that has reported the given statuses.
func (l *lab) agent(reports ...string) pane {
	l.t.Helper()
	self, _ := os.Executable()
	p := l.pane(func(base string) []string { return []string{self, "stand-in-agent", base} })
	p.until("the stand-in is up", func() bool { _, err := os.Stat(p.base + ".in"); return err == nil })
	p.report(reports...)
	return p
}

type record struct{ ID, App, State string }

func (p pane) records() []record {
	p.t.Helper()
	var got struct{ Records []record }
	p.rex(&got, "block", "call", "-s", p.id, "-b", p.id, "program_status")
	return got.Records
}

func (p pane) ctl(l string) {
	f, err := os.OpenFile(p.base+".ctl", os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		p.t.Fatal(err)
	}
	fmt.Fprintln(f, l)
	f.Close()
}

// report sends statuses and waits until Rex shows the last one.
func (p pane) report(reports ...string) {
	p.t.Helper()
	for _, r := range reports {
		p.ctl(r)
	}
	if len(reports) == 0 {
		return
	}
	want := map[string]string{}
	for _, kv := range strings.Split(reports[len(reports)-1], ":") {
		k, v, _ := strings.Cut(kv, "=")
		want[k] = v
	}
	p.until("Rex shows "+reports[len(reports)-1], func() bool {
		for _, r := range p.records() {
			if r.ID == want["id"] {
				return r.State == want["state"]
			}
		}
		return want["state"] == "clear"
	})
}

// typed opens an interactive shell, which is how a person starts agents, and types a command.
func (l *lab) typed(command func(base string) string) pane {
	l.t.Helper()
	p := l.pane(func(string) []string { return []string{"/bin/zsh", "-f", "-i"} })
	l.rex(nil, "send", "-s", p.id, "-b", p.id, command(p.base))
	l.rex(nil, "send-key", "-s", p.id, "-b", p.id, "enter")
	return p
}

func (p pane) input() string {
	data, _ := os.ReadFile(p.base + ".in")
	return string(data)
}

func (l *lab) until(what string, ok func() bool) {
	l.t.Helper()
	l.within(20*time.Second, what, ok)
}

func (l *lab) within(limit time.Duration, what string, ok func() bool) {
	l.t.Helper()
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		if ok() {
			return
		}
	}
	l.t.Fatalf("waited %v for: %s", limit, what)
}

// waiting tells the stand-in program which panes have something to read.
func (l *lab) waiting(panes ...pane) {
	list := []map[string]any{}
	for _, p := range panes {
		list = append(list, map[string]any{"pane": p.id, "new": 1, "overdue": 0, "cues": 0})
	}
	data, _ := json.Marshal(list)
	tmp := filepath.Join(l.dir, "scan.tmp")
	os.WriteFile(tmp, data, 0o600)
	os.Rename(tmp, filepath.Join(l.dir, "scan.json"))
}

func (l *lab) cued() []string    { return l.noted("cued") }
func (l *lab) adopted() []string { return l.noted("adopt") }

func (l *lab) noted(command string) []string {
	data, _ := os.ReadFile(filepath.Join(l.dir, command))
	return strings.Fields(string(data))
}

func (l *lab) start() { l.t.Helper(); l.startWith("0.3", "2") }

func (l *lab) startWith(every, gap string, more ...string) {
	l.t.Helper()
	if err := Start(l.home, l.prog, false, append(more, "every="+every, "gap="+gap)...); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lab) scripts() int {
	out, _ := exec.Command("pgrep", "-f", filepath.Join(l.home, "wake.lua")).Output()
	return len(strings.Fields(string(out)))
}

func TestLabInLongCheckout(t *testing.T) {
	standIns, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), strings.Repeat("w", 104), "wake")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(standIns, filepath.Join(dir, "testdata")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	newLab(t)
}

// A second agent at rest shows that the script did look, so a pane that got
// nothing was passed over and not just missed.
func TestWakeRule(t *testing.T) {
	cases := []struct {
		name    string
		reports []string
		want    bool
	}{
		{"idle", []string{"app=codex:state=idle"}, true},
		{"done", []string{"app=claude-code:state=done"}, true},
		{"antigravity", []string{"app=antigravity:state=idle"}, true},
		{"grok", []string{"app=grok:state=idle"}, true},
		{"helper finished", []string{"app=codex:state=idle", "id=a:state=done"}, true},
		{"working", []string{"app=codex:state=working"}, false},
		{"blocked", []string{"app=codex:state=blocked:kind=permission"}, false},
		{"error", []string{"app=codex:state=error"}, false},
		{"helper blocked on permission", []string{"app=codex:state=idle", "id=a:state=blocked:kind=permission"}, false},
		{"helper blocked on a question", []string{"app=codex:state=idle", "id=a:state=blocked:kind=question"}, false},
		{"helper blocked on a login", []string{"app=codex:state=idle", "id=a:state=blocked:kind=auth"}, false},
		{"helper blocked, no kind", []string{"app=codex:state=idle", "id=a:state=blocked"}, false},
		{"helper working", []string{"app=codex:state=done", "id=a:state=working"}, false},
		// A Claude Code whose turn has ended while a command it started still runs in the
		// background says "working" with the text "1 shell still running".
		{"claude, one background command", []string{"app=claude-code:state=working:msg=MSBzaGVsbCBzdGlsbCBydW5uaW5n", "id=a:state=working"}, true},
		{"claude, two background commands", []string{"app=claude-code:state=working:msg=MiBzaGVsbHMgc3RpbGwgcnVubmluZw==", "id=a:state=working", "id=b:state=working"}, true},
		{"claude in a turn, with a background command", []string{"app=claude-code:state=working:msg=UnVubmluZyB0aGUgdGVzdHM=", "id=a:state=working"}, false},
		{"claude at a new turn, text cleared", []string{"app=claude-code:state=working:msg=MSBzaGVsbCBzdGlsbCBydW5uaW5n", "id=a:state=working", "app=claude-code:state=working"}, false},
		{"the text without a background command", []string{"app=claude-code:state=working:msg=MSBzaGVsbCBzdGlsbCBydW5uaW5n"}, false},
		{"the text from another agent", []string{"app=codex:state=working:msg=MSBzaGVsbCBzdGlsbCBydW5uaW5n", "id=a:state=working"}, false},
		{"the text, background command blocked", []string{"app=claude-code:state=working:msg=MSBzaGVsbCBzdGlsbCBydW5uaW5n", "id=a:state=blocked:kind=permission"}, false},
		{"claude done, background command still running", []string{"app=claude-code:state=done", "id=a:state=working"}, true},
		{"claude idle, background command still running", []string{"app=claude-code:state=idle", "id=a:state=working"}, true},
		{"claude done, background command blocked", []string{"app=claude-code:state=done", "id=a:state=blocked:kind=permission"}, false},
		{"claude, a monitor", []string{"app=claude-code:state=working:msg=MSBtb25pdG9yIHN0aWxsIHJ1bm5pbmc=", "id=a:state=working"}, true},
		{"claude, a shell and a monitor", []string{"app=claude-code:state=working:msg=MSBzaGVsbCwgMSBtb25pdG9yIHN0aWxsIHJ1bm5pbmc=", "id=a:state=working", "id=b:state=working"}, true},
		{"claude, a word that is not known", []string{"app=claude-code:state=working:msg=MSBzaGVsbCwgMSBhZ2VudCBzdGlsbCBydW5uaW5n", "id=a:state=working", "id=b:state=working"}, false},
		{"not exactly the text", []string{"app=claude-code:state=working:msg=MSBzaGVsbCBzdGlsbCBydW5uaW5nLCBtb3Jl", "id=a:state=working"}, false},
		{"helper in error", []string{"app=codex:state=idle", "id=a:state=error"}, false},
		{"status from a helper alone", []string{"app=codex:id=a:state=idle"}, false},
		{"build tool", []string{"app=cargo:state=done"}, false},
		{"no status at all", nil, false},
	}
	l := newLab(t)
	var panes []pane
	for _, c := range cases {
		panes = append(panes, l.agent(c.reports...))
	}
	last := l.agent("app=codex:state=idle")
	l.waiting(append(panes, last)...)
	l.startWith("0.3", "60")
	l.until("the last pane is cued", func() bool { return strings.HasSuffix(last.input(), "\r") })
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want := ""
			if c.want {
				want = pasted + "\r"
			}
			if got := panes[i].input(); got != want {
				t.Errorf("pane received %q, want %q", got, want)
			}
		})
	}
}

// The gap between two cues is for an agent that does not react. A background command that
// reports again, or the text of a Claude Code that waits for one, is no reaction.
func TestBackgroundReportsKeepTheGap(t *testing.T) {
	l := newLab(t)
	p := l.agent("app=claude-code:state=done", "id=a:state=working", "id=b:state=working")
	l.waiting(p)
	l.startWith("0.3", "60")
	l.until("the pane is cued", func() bool { return strings.HasSuffix(p.input(), "\r") })
	p.report("id=b:state=done")
	p.report("id=a:state=working:progress=50")
	p.report("app=claude-code:state=working:msg=MSBzaGVsbCBzdGlsbCBydW5uaW5n")
	time.Sleep(3 * time.Second)
	if got := p.input(); got != pasted+"\r" {
		t.Errorf("pane received %q, want one cue", got)
	}
	// A new turn is a reaction: the next cue need not wait for the gap.
	p.report("app=claude-code:state=working")
	p.report("app=claude-code:state=done")
	l.until("the pane is cued again", func() bool { return p.input() == pasted+"\r"+pasted+"\r" })
}

func TestNothingWaitingMeansNoTyping(t *testing.T) {
	l := newLab(t)
	quiet, busy := l.agent("app=codex:state=idle"), l.agent("app=codex:state=idle")
	l.waiting(busy)
	l.start()
	l.until("the other pane is cued", func() bool { return strings.HasSuffix(busy.input(), "\r") })
	if got := quiet.input(); got != "" {
		t.Errorf("a pane with nothing to read received %q", got)
	}
}

// A prompt opens between the paste and Enter: no Enter. Once the agent is at
// rest again the next cue goes through, after the text that was left behind.
func TestStopsBeforeEnter(t *testing.T) {
	l := newLab(t)
	p := l.agent("app=codex:state=idle")
	p.ctl("trap app=codex:state=blocked:kind=permission")
	l.waiting(p)
	l.start()
	l.until("the paste arrives", func() bool { return p.input() == pasted })
	time.Sleep(3 * time.Second)
	if got := p.input(); got != pasted {
		t.Fatalf("typed into a blocked pane: %q", got)
	}
	if got := l.cued(); len(got) != 0 {
		t.Errorf("a cue without Enter was counted: %v", got)
	}
	p.report("app=codex:state=idle")
	l.until("the next cue", func() bool { return p.input() == pasted+pasted+"\r" })
}

// The pane closes right after the paste, so the second look at it fails.
func TestStopsWhenTheSecondReadFails(t *testing.T) {
	l := newLab(t)
	p, next := l.agent("app=codex:state=idle"), l.agent("app=codex:state=idle")
	p.ctl("trap exit")
	l.waiting(p, next)
	l.start()
	l.until("the cue for the next pane", func() bool { return next.input() == pasted+"\r" })
	if got := p.input(); got != pasted {
		t.Errorf("the closed pane received %q", got)
	}
	for _, id := range l.cued() {
		if id == p.id {
			t.Error("a cue without Enter was counted")
		}
	}
	log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
	at := strings.Index(string(log), p.id+"\tstopped before Enter: ")
	if at < 0 {
		t.Fatalf("wake.log does not say it stopped:\n%s", log)
	}
	t.Log(strings.SplitN(string(log[at:]), "\n", 2)[0])
}

func TestCuesAreCountedAndSpaced(t *testing.T) {
	l := newLab(t)
	p := l.agent("app=codex:state=idle")
	l.waiting(p)
	l.start()
	l.until("two cues", func() bool { return len(l.cued()) == 2 })
	info, _ := os.Stat(filepath.Join(l.dir, "cued"))
	l.waiting()
	if got := p.input(); got != pasted+"\r"+pasted+"\r" {
		t.Errorf("received %q", got)
	}
	time.Sleep(3 * time.Second)
	if again, _ := os.Stat(filepath.Join(l.dir, "cued")); again.Size() != info.Size() {
		t.Error("cued again with nothing waiting")
	}
}

func TestTabMovedToAnotherSession(t *testing.T) {
	l := newLab(t)
	p, other := l.agent("app=codex:state=idle"), l.agent("app=codex:state=idle")
	l.waiting(p)
	l.start()
	l.until("a cue before the move", func() bool { return p.input() == pasted+"\r" })
	l.waiting()
	var view struct {
		Windows []struct {
			ID string `json:"window_id"`
		}
	}
	l.rex(&view, "session", "inspect", p.session, "--json")
	l.rex(nil, "api", "call", "-s", p.session, "session.transfer_window",
		fmt.Sprintf(`{"window_id":%q,"to_session_id":%q}`, view.Windows[0].ID, other.session))
	l.waiting(p)
	l.until("a cue after the move", func() bool { return p.input() == pasted+"\r"+pasted+"\r" })
}

// A cue that cannot be counted must not be repeated every minute all night.
func TestSlowsDownWhenCuesCannotBeCounted(t *testing.T) {
	l := newLab(t)
	p := l.agent("app=codex:state=idle")
	os.Mkdir(filepath.Join(l.dir, "cued"), 0o700) // makes the stand-in's cued fail
	l.waiting(p)
	l.start()
	l.until("the cue", func() bool { return p.input() == pasted+"\r" })
	p.report("app=codex:state=working", "app=codex:state=idle") // a turn does not lift this wait
	time.Sleep(4 * time.Second)
	if got := p.input(); got != pasted+"\r" {
		t.Errorf("cued again: %q", got)
	}
}

func TestAsksAgainWhenAskingFailed(t *testing.T) {
	l := newLab(t)
	p := l.agent("app=codex:state=idle")
	block := filepath.Join(l.dir, "adopt")
	os.Mkdir(block, 0o700) // makes the stand-in's adopt fail
	l.startWith("0.3", "2", "all=1")
	time.Sleep(time.Second)
	os.Remove(block)
	l.until("it asks again", func() bool { return slices.Contains(l.adopted(), p.id) })
}

func TestKeepsGoingAfterABadScan(t *testing.T) {
	l := newLab(t)
	p := l.agent("app=codex:state=idle")
	scan := filepath.Join(l.dir, "scan.json")
	os.WriteFile(scan, []byte("not json"), 0o600)
	l.start()
	l.until("the bad scan is noted", func() bool {
		log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
		return strings.Contains(string(log), "unreadable")
	})
	l.waiting(p)
	l.until("the cue", func() bool { return p.input() == pasted+"\r" })
}

// Every known agent is offered to the program each time it comes to rest.
func TestAsksForAgentsAtRest(t *testing.T) {
	l := newLab(t)
	before, other := l.agent("app=codex:state=idle"), l.agent("app=nvim:state=idle")
	shell := l.pane(func(string) []string { return []string{"/bin/sh"} })
	busy := l.agent("app=claude-code:state=working")
	l.start()
	after := l.agent("app=grok:state=idle")
	asked := func(p pane) bool { return slices.Contains(l.adopted(), p.id) }
	l.until("the agent from before the script", func() bool { return asked(before) })
	l.until("the agent from after it", func() bool { return asked(after) })
	if asked(busy) {
		t.Error("asked for a working agent")
	}
	busy.report("app=claude-code:state=done")
	l.until("the busy agent once it rests", func() bool { return asked(busy) })
	time.Sleep(2 * time.Second)
	if n := len(l.adopted()); n != 3 || asked(shell) || asked(other) {
		t.Errorf("asked for %v, want each agent once and nothing else", l.adopted())
	}
	before.report("app=codex:state=working", "app=codex:state=idle")
	l.until("the agent that rests again", func() bool { return len(l.adopted()) == 4 })
	for _, p := range []pane{before, after, busy} {
		if p.input() != "" {
			t.Errorf("typed %q into a pane with nothing to read", p.input())
		}
	}
}

// No agent may be missed because it came to rest just while the script was starting.
func TestAsksForAgentsDuringItsOwnStart(t *testing.T) {
	l := newLab(t)
	var panes []pane
	for range 16 {
		panes = append(panes, l.agent("app=codex:state=working"))
	}
	l.start()
	for _, p := range panes {
		p.ctl("app=codex:state=idle")
		time.Sleep(25 * time.Millisecond)
	}
	for _, p := range panes {
		l.until("every agent was asked for", func() bool { return slices.Contains(l.adopted(), p.id) })
	}
}

// Rex sends no event from a session that is opened while the script is busy, so an agent
// that is at rest at once is only found by the look at every pane.
func TestAsksForAgentsItGotNoEventFrom(t *testing.T) {
	l := newLab(t)
	l.startWith("0.3", "2", "all=1")
	var panes []pane
	for range 16 {
		panes = append(panes, l.pane(func(string) []string {
			return []string{"/bin/sh", "-c", `printf '\033]7501;app=codex:state=idle\033\\'; exec /bin/cat`}
		}))
	}
	for i, p := range panes {
		l.until(fmt.Sprintf("agent %d was asked for", i), func() bool { return slices.Contains(l.adopted(), p.id) })
	}
}

// As many looks as a day has, each with every check on a blocked pane, and no
// Rex window open anywhere. Slow: WAKE_DAY=1 go test -timeout 2h -run ADay
func TestADayOfLooks(t *testing.T) {
	if os.Getenv("WAKE_DAY") == "" {
		t.Skip("set WAKE_DAY=1")
	}
	const day = 24 * 60 * 60 / 5
	l := newLab(t)
	p := l.agent("app=codex:state=blocked:kind=question")
	l.waiting(p)
	if err := Start(l.home, l.prog, false, "every=0.01", "gap=60", "all=0.12"); err != nil {
		t.Fatal(err)
	}
	reach := func(looks int64) {
		for {
			if fi, err := os.Stat(filepath.Join(l.dir, "looks")); err == nil && fi.Size() >= looks {
				break
			}
			time.Sleep(time.Second)
			if l.scripts() != 1 {
				t.Fatal("the script is gone")
			}
		}
		pid, _ := exec.Command("pgrep", "-f", filepath.Join(l.home, "wake.lua")).Output()
		use, _ := exec.Command("ps", "-o", "rss=,time=", "-p", strings.TrimSpace(string(pid))).Output()
		t.Logf("after %d looks, memory in KB and processor time: %s", looks, strings.TrimSpace(string(use)))
	}
	reach(500)
	reach(day / 2)
	reach(day)
	if p.input() != "" {
		t.Errorf("typed into a blocked pane: %q", p.input())
	}
	p.report("app=codex:state=done")
	l.until("the cue", func() bool { return p.input() == pasted+"\r" })
}

// The server named for AgentChute wins over the one the pane belongs to.
func TestUsesTheNamedServer(t *testing.T) {
	l := newLab(t)
	t.Setenv("REX_SERVER", "unix://"+filepath.Join(l.dir, "nobody.sock"))
	p := l.agent("app=codex:state=idle")
	l.waiting(p)
	l.start()
	l.until("the cue", func() bool { return p.input() == pasted+"\r" })
}

// Without a server the script ends at once, and with a stuck one no second can start. The
// caller has to hear of both, or nobody is cued and nobody knows.
func TestSaysWhenNoScriptRuns(t *testing.T) {
	l := newLab(t)
	l.stop()
	err := Start(l.home, l.prog, false)
	if err == nil || !strings.Contains(err.Error(), "no Rex server") {
		t.Errorf("without a server: %v", err)
	}
	lock, err := os.OpenFile(filepath.Join(l.home, "wake.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if err := Start(l.home, l.prog, false); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Errorf("with the lock taken: %v", err)
	}
	lock.Close()
	l.serve()
	l.srv.Process.Signal(syscall.SIGSTOP)
	err = Start(l.home, l.prog, false)
	l.srv.Process.Signal(syscall.SIGCONT)
	if err == nil || !strings.Contains(err.Error(), "not answered") {
		t.Errorf("with a server that does not answer: %v", err)
	}
}

func TestOneScriptAndBackAfterServerRestart(t *testing.T) {
	l := newLab(t)
	for range 5 {
		l.start()
	}
	l.until("a script runs", func() bool { return l.scripts() > 0 })
	time.Sleep(time.Second)
	if n := l.scripts(); n != 1 {
		t.Fatalf("%d scripts run, want 1", n)
	}
	l.stop()
	l.until("the script ends with its server", func() bool { return l.scripts() == 0 })
	l.serve()
	l.start()
	p := l.agent("app=codex:state=idle")
	l.waiting(p)
	l.until("a cue after the restart", func() bool { return strings.HasSuffix(p.input(), "\r") })
}

func TestFocusDoesNotChangeCues(t *testing.T) {
	l := newLab(t)
	a := l.agent("app=codex:state=idle")
	self, _ := os.Executable()
	base := filepath.Join(l.dir, "second")
	if err := os.WriteFile(base+".ctl", nil, 0600); err != nil {
		t.Fatal(err)
	}
	var split struct {
		IDs []string `json:"block_ids"`
	}
	l.rex(&split, "split", "-s", a.session, "-b", a.id, "--shell=none", "--json", "--", self, "stand-in-agent", base)
	b := pane{l, split.IDs[0], a.session, base}
	b.until("second stand-in starts", func() bool { _, err := os.Stat(base + ".in"); return err == nil })
	b.report("app=codex:state=idle")
	l.rex(nil, "focus", "-s", a.session, a.id)
	var view struct {
		Windows []struct {
			Focused string `json:"focused_block_id"`
		}
	}
	l.rex(&view, "session", "inspect", a.session, "--json")
	if len(view.Windows) != 1 || view.Windows[0].Focused != a.id || b.id == a.id {
		t.Fatal("expected two panes with the first focused", view)
	}
	l.waiting(a, b)
	l.startWith("0.3", "60")
	l.until("the focused and the unfocused pane receive the cue", func() bool {
		return a.input() == pasted+"\r" && b.input() == pasted+"\r"
	})
}

func TestReplacementRetainsWaits(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("failedCount=%t", failed), func(t *testing.T) {
			l := newLab(t)
			p := l.agent("app=codex:state=idle")
			if failed {
				if err := os.Mkdir(filepath.Join(l.dir, "cued"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			l.waiting(p)
			l.startWith("0.3", "60")
			l.until("the first cue is recorded", func() bool {
				if !failed {
					return len(l.cued()) == 1
				}
				log, _ := os.ReadFile(filepath.Join(l.home, "wake.log"))
				return strings.Contains(string(log), "next try in an hour")
			})
			// Request the old script's normal exit, then take the same lock.
			if err := os.WriteFile(filepath.Join(l.home, "wake.token"), []byte("next"), 0600); err != nil {
				t.Fatal(err)
			}
			l.until("the old script exits", func() bool { return l.scripts() == 0 })
			if failed {
				if err := os.Remove(filepath.Join(l.dir, "cued")); err != nil {
					t.Fatal(err)
				}
			}
			next := l.agent("app=codex:state=done")
			l.waiting(p, next)
			// Overlap the normal gap with the entire failed-count wait.
			// A replacement must retain the reason for the wait.
			l.startWith("0.3", "3600")
			l.until("the replacement cues another pane", func() bool { return next.input() == pasted+"\r" })
			p.report("app=codex:state=working")
			p.report("app=codex:state=done")
			if failed {
				time.Sleep(time.Second)
				if p.input() != pasted+"\r" {
					t.Fatal("the one-hour wait was lost")
				}
			} else {
				if p.input() != pasted+"\r" {
					t.Fatal("the gap was lost")
				}
				l.until("a new turn lifts the normal gap", func() bool { return p.input() == pasted+"\r"+pasted+"\r" })
			}
		})
	}
}

func TestInvalidWakeDeadlines(t *testing.T) {
	for _, kind := range []string{"far future", "directory"} {
		t.Run(kind, func(t *testing.T) {
			l := newLab(t)
			p := l.agent("app=codex:state=idle")
			q := l.agent("app=grok:state=done")
			if err := os.MkdirAll(l.home, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(l.home, "wake.token.wait")
			if kind == "directory" {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				data := p.id + " 99999999999 1\n" + q.id + " 99999999999 0\n"
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			l.waiting(p, q)
			l.startWith("0.3", "60")
			l.within(5*time.Second, "both panes cued despite damaged wait data", func() bool {
				return p.input() == pasted+"\r" && q.input() == pasted+"\r"
			})
		})
	}
}

func TestWakeSurvivesScanErrors(t *testing.T) {
	l := newLab(t)
	// A scan that ran but failed still has a runnable program.
	script := fmt.Sprintf("#!/bin/sh\necho attempted >> '%s'\nexit 1\n", filepath.Join(l.dir, "attempts"))
	if err := os.WriteFile(l.prog, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	l.start()
	l.within(5*time.Second, "five failed scans without stopping", func() bool { return len(l.noted("attempts")) >= 5 })
}

func TestSharedStatusProbeDoesNotSuppressStart(t *testing.T) {
	l := newLab(t)
	if err := os.MkdirAll(l.home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.home, "wake.log"), []byte("watching previous\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Hold the read lock from Status long enough to overlap the start.
	reader, err := os.OpenFile(filepath.Join(l.home, "wake.lock"), os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := syscall.Flock(int(reader.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	release := time.AfterFunc(250*time.Millisecond, func() { reader.Close() })
	defer release.Stop()
	l.start()
	if l.scripts() != 1 {
		t.Fatal("the old log and a shared reader suppressed the new script")
	}
}
