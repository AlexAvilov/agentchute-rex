package wake

import (
	"encoding/json"
	"fmt"
	"net"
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

const invitation = "[agentchute] run agentchute-rex join and do what it prints"

func secondServer(t *testing.T) *lab {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ac-host-")
	if err != nil {
		t.Fatal(err)
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	team := filepath.Join(dir, "team")
	if err := os.Mkdir(team, 0700); err != nil {
		t.Fatal(err)
	}
	l := &lab{t: t, dir: team, home: filepath.Join(dir, "ch"), url: "unix://" + dir + "/server.sock", prog: filepath.Join(dir, ".local/bin/agentchute-rex")}
	l.hostEnv = append(os.Environ(), "AGENTCHUTE_REX_HOME="+l.home, "AGENTCHUTE_REX_SERVER="+l.url, "REX_SERVER="+l.url, "PATH="+dir+"/.local/bin:"+filepath.Dir(rexPath)+":/usr/bin:/bin:/usr/sbin:/sbin")
	for _, key := range []string{"HOME", "REX_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "TMPDIR"} {
		l.hostEnv = append(l.hostEnv, key+"="+dir)
	}
	if err := os.WriteFile(filepath.Join(team, "rex.lua"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	l.serve()
	t.Cleanup(l.stop)
	return l
}

func (l *lab) command(args ...string) string {
	l.t.Helper()
	cmd := exec.Command(l.prog, args...)
	cmd.Dir = l.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		l.t.Fatalf("command %v: %v %s", args, err, out)
	}
	return string(out)
}

func expect(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Fatalf("want %q in %q", want, got)
		}
	}
}

func (l *lab) blockIDs(session string) []string {
	l.t.Helper()
	var list struct {
		Blocks []struct {
			ID string `json:"block_id"`
		}
	}
	l.rex(&list, "block", "ls", "-s", session, "--json")
	var ids []string
	for _, b := range list.Blocks {
		ids = append(ids, b.ID)
	}
	slices.Sort(ids)
	return ids
}

func (l *lab) expectBlocks(session string, before []string) {
	l.t.Helper()
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		after := l.blockIDs(session)
		if slices.Equal(before, after) {
			return
		}
		if time.Now().After(end) {
			l.t.Fatalf("housekeeping changed host blocks from %v to %v", before, after)
		}
	}
}

func readText(path string) string { b, _ := os.ReadFile(path); return string(b) }

func (p pane) joinOnInvitation() {
	// Only this stand-in runs the mail program. It waits for Enter, so an
	// interrupted paste can never satisfy the invitation.
	p.ctl(fmt.Sprintf(`run while ! grep -q "$(printf '\r')" '%s.in'; do sleep .05; done; '%s' join`, p.base, p.prog))
}

func remoteTeam(t *testing.T) (*lab, *lab, pane, pane) {
	t.Helper()
	home := newTeam(t)
	host := secondServer(t)
	alice := home.member("codex", "alice")
	bob := host.open("codex")
	t.Cleanup(func() {
		for _, d := range mustGlob(t, home.home+"/link-*") {
			if t.Failed() {
				t.Log("link", readText(d+"/link.log"), "wake", readText(d+"/wake.log"), "join", readText(bob.base+".out"), "problem", readText(d+"/problem"))
			}
			os.WriteFile(d+"/wake.token", []byte("stop"), 0600)
		}
		os.Remove(home.home + "/hosts.json")
	})
	bob.joinOnInvitation()
	out := home.command("remote", host.url, bob.id)
	t.Log(out)
	expect(t, out, "Installed", "joined as codex")
	expect(t, readText(bob.base+".in"), invitation+"\x1b[201~\r")
	host.until("join completed", func() bool { return strings.Contains(readText(bob.base+".out"), "on your first turn") })
	return home, host, alice, bob
}

func TestRemoteTeam(t *testing.T) {
	home, host, alice, bob := remoteTeam(t)
	expect(t, readText(host.dir+"/CLAUDE.md"), "@AGENTS.md")
	expect(t, home.command("remote"), host.url, host.dir, "link running")
	expect(t, alice.run("who"), bob.id+" "+host.url)
	expect(t, bob.run("who"), alice.id, bob.id+" "+host.url)
	var blocks struct {
		Blocks []struct {
			Label string
			ID    string `json:"block_id"`
		}
	}
	host.rex(&blocks, "block", "ls", "-s", bob.id, "--json")
	renamed := false
	for _, b := range blocks.Blocks {
		renamed = renamed || b.ID == bob.id && b.Label == "codex"
	}
	if !renamed {
		t.Fatalf("rename: %+v", blocks)
	}
	idle := host.open("codex")
	bob.report("app=codex:state=working")
	ask := strings.Fields(alice.run("send --to codex --reply-by 1s --body hello"))[1]
	time.Sleep(6 * time.Second)
	bob.report("app=codex:state=blocked")
	time.Sleep(6 * time.Second)
	if bob.cues() != 0 || idle.input() != "" || strings.Contains(alice.run("who"), idle.id) {
		t.Fatal("busy pane cued or idle pane adopted")
	}
	bob.report("app=codex:state=idle")
	host.until("a remote cue", func() bool { return bob.cues() == 1 })
	expect(t, bob.run("check"), "hello", ask)
	expect(t, alice.run("check"), "Overdue", ask)
	expect(t, alice.run("nudge "+bob.id), "1 unanswered")
	expect(t, bob.run("check"), "hello")
	expect(t, bob.run("send --reply-to "+ask+" --body hi"), alice.id)
	expect(t, alice.run("check"), "reply to "+ask, "│ hi")
	expect(t, idle.run("join"), "Joined as codex-2")
	host.rex(nil, "block", "close", idle.id, "-s", idle.id)
	home.until("two remote scans drop a closed pane", func() bool { return readText(home.home+"/panes/"+idle.id) == "" })
	expect(t, bob.run("send --to alice --ask --body question"), alice.id)
	expect(t, alice.run("check"), "question")
	expect(t, bob.run("nudge "+alice.id), "1 unanswered")
	expect(t, alice.run("check"), "question")
	// Local and remote teams on the same host remain separate after chdir.
	local, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	init := exec.Command(host.prog, "init")
	init.Dir, init.Env = local, host.hostEnv
	if data, err := init.CombinedOutput(); err != nil {
		t.Fatalf("init host team: %s %v", data, err)
	}
	localPane := host.pane(func(base string) []string {
		return []string{"/bin/sh", "-c", `cd "$1" && exec "$2" stand-in-agent "$3"`, "local", local, host.program("grok"), base}
	})
	localPane.report("app=grok:state=idle")
	expect(t, localPane.run("join local"), "Joined as local", local)
	localPane.ctl("chdir " + host.dir)
	if strings.Contains(localPane.run("who"), alice.id) {
		t.Fatal("local agent read the away team")
	}
	bob.ctl("chdir " + local)
	expect(t, bob.run("who"), alice.id)
	expect(t, home.command("remote", host.url, bob.id), "joined as codex")
	if strings.Count(bob.input(), invitation) != 1 {
		t.Fatal("already joined pane invited again")
	}
	expect(t, bob.run("leave"), "Left team")
	cmd := exec.Command(home.prog, "remote", host.url, bob.id)
	cmd.Dir = home.dir
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "join <name>") || strings.Count(bob.input(), invitation) != 1 {
		t.Fatal("opt-out", string(out), err)
	}
	if !strings.Contains(readText(home.home+"/panes/"+bob.id), `"left":true`) {
		t.Fatal("invitation cleared opt-out")
	}
	expect(t, bob.run("join bob"), "Joined as bob")
	expect(t, home.command("remote", host.url, host.dir+"/", "--remove"), "Disconnected")
	if strings.Contains(alice.run("who"), bob.id) {
		t.Fatal("member left over")
	}
	home.within(15*time.Second, "remote wake stopped", func() bool { return Status(mustGlob(t, home.home+"/link-*")[0]) != nil })
}

func mustGlob(t *testing.T, pat string) []string {
	t.Helper()
	names, err := filepath.Glob(pat)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// A process must match the unique private server and exact command before
// tests may interrupt it. Do not signal a PID taken from the network.
func privateProcess(t *testing.T, pattern string) *os.Process {
	t.Helper()
	list, err := exec.Command("/bin/ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		t.Fatal(err)
	}
	var target *os.Process
	for _, line := range strings.Split(string(list), "\n") {
		if strings.HasSuffix(line, pattern) {
			pid, err := strconv.Atoi(strings.Fields(line)[0])
			if target != nil || err != nil || pid <= 1 {
				t.Fatal("ambiguous process", pattern)
			}
			target, err = os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if target == nil {
		t.Fatal("private process not found", pattern)
	}
	return target
}

func (host *lab) connected() bool {
	c, err := net.DialTimeout("unix", host.home+"/home.sock", time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	var hello struct{ Home string }
	if json.NewDecoder(c).Decode(&hello) != nil {
		return false
	}
	return hello.Home != ""
}

func TestRemoteReinviteRepairsSetup(t *testing.T) {
	home, host, _, bob := remoteTeam(t)
	defer home.command("remote", host.url, host.dir, "--remove")
	agents := host.dir + "/AGENTS.md"
	for _, path := range []string{agents, host.home + "/away.json"} {
		before := readText(path)
		info, err := os.Stat(agents)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		out := home.command("remote", host.url, bob.id)
		expect(t, out, "joined as codex")
		if before == "" || readText(path) != before {
			t.Error("invitation did not restore", path)
		}
		if path == agents {
			expect(t, out, "Updated AGENTS.md")
		} else {
			if after, err := os.Stat(agents); err != nil || !os.SameFile(info, after) || !info.ModTime().Equal(after.ModTime()) {
				t.Fatal("repairing away.json rewrote AGENTS.md", err)
			}
			expect(t, out, "Checked AGENTS.md")
		}
		if strings.Contains(out, "Installed") || strings.Count(bob.input(), invitation) != 1 {
			t.Fatal("repeated installation or invitation", out)
		}
	}
}

func TestRemoteRecovery(t *testing.T) {
	home, host, alice, bob := remoteTeam(t)
	link := mustGlob(t, home.home+"/link-*")[0]
	// A label that now reaches a different server cannot supply any scan.
	cfg := home.home + "/hosts.json"
	saved := readText(cfg)
	var settings map[string]map[string]any
	if err := json.Unmarshal([]byte(saved), &settings); err != nil {
		t.Fatal(err)
	}
	settings[host.url]["ID"] = "different"
	changed, _ := json.Marshal(settings)
	set := func(data []byte) {
		if err := os.WriteFile(cfg+".new", data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(cfg+".new", cfg); err != nil {
			t.Fatal(err)
		}
	}
	set(changed)
	cmd := exec.Command(home.prog, "look", host.url, "scan")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "host_id changed") {
		t.Fatal(string(out), err)
	}
	expect(t, alice.run("who"), "host_id changed")
	set([]byte(saved))
	// Record that each accepted socket reaches the newly installed program.
	old := home.prog + ".old"
	if err := os.Rename(home.prog, old); err != nil {
		t.Fatal(err)
	}
	wrapper := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = handle ]; then touch '%s/updated'; fi\nexec '%s' \"$@\"\n", link, old)
	if err := os.WriteFile(home.prog, []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	expect(t, bob.run("who"), alice.id)
	if _, err := os.Stat(link + "/updated"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, home.prog); err != nil {
		t.Fatal(err)
	}
	f := privateProcess(t, "-S "+host.url+" forward new -s "+bob.session+" -R "+host.home+"/home.sock:"+link+"/in")
	if err := f.Kill(); err != nil {
		t.Fatal(err)
	}
	host.until("forward back", host.connected)
	parent := privateProcess(t, home.prog+" link "+host.url)
	if err := parent.Kill(); err != nil {
		t.Fatal(err)
	}
	host.until("link stopped", func() bool { return !host.connected() })
	expect(t, alice.run("who"), "no link running")
	os.Remove(bob.base + ".out")
	bob.ctl("run '" + bob.prog + "' send --to alice --body lost")
	host.until("explicit refusal", func() bool { return strings.Contains(readText(bob.base+".out"), "nothing was sent or read") })
	expect(t, alice.run("check"), "No new mail.")
	alice.run("send --to codex --body wake")
	host.until("link reuses surviving forward", host.connected)
	expect(t, bob.run("check"), "wake")
	host.stop()
	expect(t, alice.run("who"), "host not reachable")
	expect(t, alice.run("send --to codex --body later"), "stored at home")
	host.serve()
	host.until("reconnected after restart", host.connected)
	host.until("wake relaunched", func() bool { return Status(link) == nil })
	host.rex(nil, "session", "kill", bob.session)
	host.until("forward re-created in new session", host.connected)
	next := host.open("claude")
	expect(t, next.run("join"), "Joined as claude")
	expect(t, next.run("send --to alice --body recovered"), alice.id)
	expect(t, alice.run("check"), "recovered")
	expect(t, home.command("remote", host.url, host.dir, "--remove"), "Disconnected")
}

// No reply is accepted after the greeting's deadline, even when both
// processes were suspended and an entire request is already buffered.
func TestLateRequest(t *testing.T) {
	home, host, alice, bob := remoteTeam(t)
	c, err := net.Dial("unix", host.home+"/home.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var hello struct{ Version int }
	if err := json.NewDecoder(c).Decode(&hello); err != nil {
		t.Fatal(err)
	}
	var m struct {
		PID              int
		Program, Started string
	}
	if err := json.Unmarshal([]byte(readText(home.dir+"/.agentchute-rex/team/"+bob.id)), &m); err != nil {
		t.Fatal(err)
	}
	handler := privateProcess(t, home.prog+" handle "+host.url)
	if err := handler.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10500 * time.Millisecond)
	json.NewEncoder(c).Encode(map[string]any{"Version": hello.Version, "Cmd": "leave", "Pane": bob.id, "Caller": map[string]any{"Dir": host.dir, "Started": m.Started, "PID": m.PID, "Program": m.Program}})
	handler.Signal(syscall.SIGCONT)
	c.SetDeadline(time.Now().Add(3 * time.Second))
	c.Read(make([]byte, 1))
	expect(t, alice.run("who"), bob.id)
	home.command("remote", host.url, host.dir, "--remove")
}

func TestRemoteWaiter(t *testing.T) {
	home, host, _, _ := remoteTeam(t)
	defer home.command("remote", host.url, host.dir, "--remove")
	dir := mustGlob(t, home.home+"/link-*")[0]
	home.until("first host watcher", func() bool { return strings.HasPrefix(readText(dir+"/wake.log"), "watching ") })
	first := readText(dir + "/wake.token")
	// A local waiter replaces only the local watcher. A top-level wake
	// also refreshes the host watcher, which must keep its host argument.
	t.Setenv(waiterID, "tMARK")
	home.command("wake")
	home.until("local waiter", func() bool {
		return strings.HasPrefix(readText(home.home+"/wake.log"), "watching tMARK ")
	})
	if readText(dir+"/wake.token") != first {
		t.Fatal("local waiter replaced the host watcher")
	}
	t.Setenv(waiterID, "")
	home.command("wake")
	home.until("replacement host watcher", func() bool {
		id := readText(dir + "/wake.token")
		return id != "" && id != first && strings.HasPrefix(readText(dir+"/wake.log"), "watching "+id)
	})
	list, err := exec.Command("/bin/ps", "-axww", "-o", "command=").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(list), "\n") {
		if strings.Contains(line, " do "+dir+"/wake.lua ") {
			if !strings.Contains(line+" ", " host="+host.url+" ") {
				t.Fatal("watcher lost its host", line)
			}
			return
		}
	}
	t.Fatal("host watcher missing")
}

func TestRemoteSlowLink(t *testing.T) {
	home, host := newTeam(t), secondServer(t)
	bob := host.open("codex")
	before := host.blockIDs(bob.session)
	bob.joinOnInvitation()
	// Hold the first forward past the timeout for a single Rex call.
	bin := t.TempDir()
	t.Setenv("REAL_REX", rexPath)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	const slow = `#!/bin/sh
case "$*" in *"forward new"*) sleep 6;; esac
exec "$REAL_REX" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "rex"), []byte(slow), 0700); err != nil {
		t.Fatal(err)
	}
	defer host.expectBlocks(bob.session, before)
	defer home.command("remote", host.url, host.dir, "--remove")
	expect(t, home.command("remote", host.url, bob.id), "joined as codex")
}

func TestRemoteFailedSetup(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		want          []string
	}{
		{"error", "echo 'setup failed' >&2", []string{"setup failed", "exit status 2"}},
		// Home stops waiting after five seconds. The host must still close
		// the failed command's pane on its own.
		{"timeout", "sleep 6", []string{"context deadline exceeded"}},
		// Replace the private result with a directory so cleanup's rm -f fails.
		{"cleanup", `set -e
set -- "$HOME"/.agentchute-*
test "$#" = 1
mv "$1" "$HOME/saved-result"
mkdir "$1"`, []string{"cannot read host command result", "is a directory"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, host := newTeam(t), secondServer(t)
			bob := host.open("codex")
			before := host.blockIDs(bob.session)
			program := home.dir + "/" + tc.name
			if err := os.WriteFile(program, []byte("#!/bin/sh\n"+tc.command+"\nexit 2\n"), 0700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(home.prog, "remote", host.url, bob.id, "--program", program)
			cmd.Dir = home.dir
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatal("failed setup reported success")
			}
			expect(t, string(out), tc.want...)
			host.expectBlocks(bob.session, before)
			if files := mustGlob(t, filepath.Dir(host.dir)+"/.agentchute-*"); tc.name != "cleanup" && len(files) != 0 {
				t.Fatal("left host result files", files)
			}
		})
	}
}

func TestRemoteInvitationStatus(t *testing.T) {
	l := newLab(t)
	err := Invite(l.dir, l.url, "different", "block:unused", "codex", 123)
	if err == nil || !strings.Contains(err.Error(), "host_id changed") {
		t.Fatal("missing server identity error", err)
	}
	var s struct {
		ID string `json:"host_id"`
	}
	l.rex(&s, "api", "call", "server.status")
	done := make(chan error, 1)
	go func() { done <- Invite(l.dir, l.url, s.ID, "block:unused", "codex", 123) }()
	l.until("invitation looking for the pane", func() bool {
		return strings.Contains(readText(l.dir+"/server.log"), "target.resolve")
	})
	l.stop()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "cannot check Rex server status") {
		t.Fatal("missing status error after disconnect", err)
	}
}

func TestRemoteInvitations(t *testing.T) {
	home, host, _, bob := remoteTeam(t)
	blocked, silent, interrupted := host.open("codex"), host.open("claude"), host.open("grok")
	blocked.report("app=codex:state=blocked")
	interrupted.ctl("trap app=grok:state=working")
	swapped := host.open("codex")
	// Keep the PID and the first agent's status while changing to another
	// recognized executable. A PID-only check would submit the invitation.
	replacement := swapped.base + "-replacement"
	if err := os.WriteFile(replacement+".ctl", []byte("app=codex:state=idle\n"), 0600); err != nil {
		t.Fatal(err)
	}
	swapped.ctl("trap become exec '" + host.program("claude") + "' stand-in-agent '" + replacement + "'")
	cmds := map[pane]string{swapped: "invitation interrupted", blocked: "not at rest in time", silent: "no join within", interrupted: "invitation interrupted"}
	results := make(chan string, len(cmds))
	for p, want := range cmds {
		go func() {
			cmd := exec.Command(home.prog, "remote", host.url, p.id)
			cmd.Dir = home.dir
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), want) || p == blocked && !strings.Contains(string(out), "capture -b "+p.id) {
				results <- fmt.Sprintf("want %s, got %v: %s", want, err, out)
				return
			}
			results <- ""
		}()
	}
	// A replacement must use the installed copy and leave exactly one watcher.
	d := mustGlob(t, home.home+"/link-*")[0]
	token := readText(d + "/wake.token")
	home.command("wake")
	home.until("remote watcher replaced", func() bool {
		now := readText(d + "/wake.token")
		return now != "" && now != token && strings.HasPrefix(readText(d+"/wake.log"), "watching "+now)
	})
	for range cmds {
		if err := <-results; err != "" {
			t.Error(err)
		}
	}
	if _, err := os.Stat(replacement + ".in"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(swapped.input(), invitation) != 1 || strings.Contains(swapped.input()+readText(replacement+".in"), "\r") {
		t.Fatal("Enter reached a different agent")
	}
	if blocked.input() != "" || strings.Count(silent.input(), invitation) != 1 || !strings.HasSuffix(silent.input(), "\r") || strings.Count(interrupted.input(), invitation) != 1 || strings.Contains(interrupted.input(), "\r") {
		t.Errorf("blocked %q, silent %q, interrupted %q", blocked.input(), silent.input(), interrupted.input())
	}
	expect(t, bob.run("who"), bob.id)
	home.command("remote", host.url, host.dir, "--remove")
}

func TestRemoteSilentLine(t *testing.T) {
	l := newLab(t)
	l.agent("app=codex:state=idle")
	var s struct {
		ID string `json:"host_id"`
	}
	l.rex(&s, "api", "call", "server.status")
	path := l.dir + "/quiet"
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	silent := make(chan struct{})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			upstream, err := net.Dial("unix", strings.TrimPrefix(l.url, "unix://"))
			if err != nil {
				c.Close()
				return
			}
			// Leave both endpoints open, but stop forwarding requests and replies.
			pipe := func(dst, src net.Conn) {
				defer dst.Close()
				buf := make([]byte, 32768)
				for {
					n, err := src.Read(buf)
					if err != nil {
						return
					}
					select {
					case <-silent:
						continue
					default:
					}
					if _, err = dst.Write(buf[:n]); err != nil {
						return
					}
				}
			}
			go pipe(c, upstream)
			go pipe(upstream, c)
		}
	}()
	t.Setenv("AGENTCHUTE_REX_SERVER", "unix://"+path)
	if err := Start(l.home, l.prog, false, "host=unix://"+path, "hostid="+s.ID, "every=0.3"); err != nil {
		t.Fatal(err)
	}
	l.until("remote event subscription and a second look", func() bool { return len(readText(l.dir+"/looks")) >= 2 })
	if got := readText(l.dir + "/adopt"); got != "" {
		t.Fatalf("remote script invoked adopt: %s", got)
	}
	close(silent)
	l.within(50*time.Second, "silent watcher relinquished its lock", func() bool { return Status(l.home) != nil })
	expect(t, readText(l.home+"/wake.log"), "remote Rex unavailable or changed")
}

func TestRemoteProgramMoved(t *testing.T) {
	home, host, alice, bob := remoteTeam(t)
	dir := mustGlob(t, home.home+"/link-*")[0]
	parent := privateProcess(t, home.prog+" link "+host.url)
	if err := parent.Kill(); err != nil {
		t.Fatal(err)
	}
	host.until("first link stopped", func() bool { return !host.connected() })
	// A temporary copy starts the replacement. Delete it with the link
	// still running, then repair using only the installed program.
	copyPath := home.dir + "/temporary"
	data, err := os.ReadFile(home.prog)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, data, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(copyPath, "wake")
	cmd.Dir = home.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	host.until("temporary copy serving", host.connected)
	replacement := privateProcess(t, copyPath+" link "+host.url)
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	host.until("missing handler refused", func() bool { return !host.connected() })
	expect(t, home.command("remote"), "needs repair")
	home.command("wake")
	host.until("handler at new path", host.connected)
	expect(t, bob.run("who"), alice.id)
	if err := replacement.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("link exited", err)
	}
	// Force the supervisor to start a watcher after the move. A successful
	// in-place token replacement by wake alone would not prove this.
	if err := os.WriteFile(dir+"/wake.token", []byte("test stop"), 0600); err != nil {
		t.Fatal(err)
	}
	host.within(20*time.Second, "new watcher", func() bool {
		token := readText(dir + "/wake.token")
		return token != "" && token != "test stop" && strings.HasPrefix(readText(dir+"/wake.log"), "watching "+token)
	})
	alice.run("send --to " + bob.id + " --body restored")
	host.until("repaired watcher cued host", func() bool { return bob.cues() == 1 })
	expect(t, bob.run("check"), "restored")
	home.command("remote", host.url, host.dir, "--remove")
}

func TestRemoveAfterTeamDeletion(t *testing.T) {
	home, host, _, bob := remoteTeam(t)
	root := filepath.Join(home.dir, ".agentchute-rex")
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	refuse := func(want string, args ...string) {
		t.Helper()
		cmd := exec.Command(home.prog, args...)
		cmd.Dir = home.dir
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("unexpected success for %v: %s", args, out)
		}
		expect(t, string(out), root, want)
	}
	refuse("no such file", "remote", host.url, bob.id)
	if err := os.WriteFile(root, nil, 0600); err != nil {
		t.Fatal(err)
	}
	refuse("must be a directory", "remote", host.url, host.dir, "--remove")
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	expect(t, home.command("remote", host.url, host.dir, "--remove"), "Disconnected.")
	if home.command("remote") != "" || strings.Contains(readText(host.home+"/away.json"), host.dir) {
		t.Fatal("remote folder still connected")
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("removal recreated the team directory", err)
	}
}

func TestRemoveLostHost(t *testing.T) {
	for _, mode := range []string{"offline", "different server"} {
		t.Run(mode, func(t *testing.T) {
			home, host, alice, bob := remoteTeam(t)
			host.stop()
			if mode == "different server" {
				// Resolve the same address to the other private server.
				path := strings.TrimPrefix(host.url, "unix://")
				os.Remove(path)
				if err := os.Symlink(strings.TrimPrefix(home.url, "unix://"), path); err != nil {
					t.Fatal(err)
				}
			}
			out := home.command("remote", host.url, host.dir+"/", "--remove")
			expect(t, out, "at home only", "away.json", "forward", "AGENTS.md")
			if mode == "different server" {
				expect(t, out, "host_id changed")
			}
			if home.command("remote") != "" || strings.Contains(alice.run("who"), bob.id) {
				t.Fatal("home retained lost host")
			}
			expect(t, readText(host.home+"/away.json"), host.dir)
			if _, err := os.Stat(home.home + "/away.json"); !os.IsNotExist(err) {
				t.Fatal("touched replacement server", err)
			}
		})
	}
}

func TestMissingLaunchFolder(t *testing.T) {
	home, host := newTeam(t), secondServer(t)
	first := host.open("claude")
	base := host.dir + "/fallback"
	var made struct {
		IDs []string `json:"block_ids"`
	}
	host.rex(&made, "run", "-s", first.session, "-c", host.dir+"/missing", "--json", "--", host.program("codex"), "stand-in-agent", base)
	if len(made.IDs) != 1 {
		t.Fatal(made)
	}
	host.until("agent started in fallback folder", func() bool { _, err := os.Stat(base + ".in"); return err == nil })
	before := host.blockIDs(first.session)
	cmd := exec.Command(home.prog, "remote", host.url, made.IDs[0])
	cmd.Dir = home.dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("accepted $HOME")
	}
	expect(t, string(out), "rex run -c", "$HOME")
	host.expectBlocks(first.session, before)
	for _, path := range []string{host.prog, host.home + "/away.json", filepath.Dir(host.dir) + "/AGENTS.md", filepath.Dir(host.dir) + "/CLAUDE.md"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("setup wrote", path, err)
		}
	}
}
