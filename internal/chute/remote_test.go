package chute

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Give b a registered remote identity after seeding its mailbox locally.
// The launch path deliberately does not exist on this machine.
func (f *fixture) paired() (App, request) {
	f.t.Helper()
	q := request{Cmd: "check", Pane: b, Version: protocol, Caller: Agent{Program: "codex", PID: 42, Started: "earlier", Dir: "/only/on/host"}}
	app := f.app(b, io.Discard)
	app.origin = "other"
	app.hosts = hosts{"other": {Home: "pair", ID: "other-id", Dirs: map[string]string{q.Caller.Dir: f.team}}}
	m := member{Address: Address{b, f.team}, Name: "remote", Host: "other", Program: "codex", PID: 42, Started: "earlier", Launch: q.Caller.Dir}
	for _, err := range []error{app.saveHosts(), m.save(), save(filepath.Join(f.home, "panes", b), pointer{Team: f.team, Host: m.Host})} {
		if err != nil {
			f.t.Fatal(err)
		}
	}
	return app, q
}

func (f *fixture) begin(app App) (net.Conn, *json.Decoder, <-chan error) {
	client, server := net.Pipe()
	f.t.Cleanup(func() { client.Close() })
	done := make(chan error, 1)
	go func() { done <- app.handle(server) }()
	in := json.NewDecoder(client)
	var g greeting
	if err := in.Decode(&g); err != nil || g.Home != "pair" || g.Version != protocol {
		f.t.Fatal(g, err)
	}
	return client, in, done
}

func (f *fixture) exchange(app App, q request, confirm bool) answer {
	f.t.Helper()
	c, in, done := f.begin(app)
	if err := json.NewEncoder(c).Encode(q); err != nil {
		f.t.Fatal(err)
	}
	var ans answer
	if err := in.Decode(&ans); err != nil {
		f.t.Fatal(err)
	}
	if ans.Offer && confirm {
		fmt.Fprintln(c, "printed")
		var end answer
		if err := in.Decode(&end); err != nil || end.Error != "" {
			f.t.Fatal(err, end)
		}
	}
	c.Close()
	<-done
	return ans
}

func TestRemoteHelp(t *testing.T) {
	f := newFixture(t)
	contains(t, f.run("", "remote", "--help"),
		"rex -S HOST block ls -s SESSION --short=false", "rex -S HOST block ls -s NAME --short=false",
		"copy of the agentchute-rex repo", "--program FILE",
		"agentchute-rex remote from the shell", "agentchute-rex who inside a joined agent")
	err := f.app("", io.Discard).Run("remote", "host", "abc123")
	if err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("expected a one-line short ID error, got %v", err)
	}
	contains(t, err.Error(), "short", "block:", "rex -S HOST block ls -s SESSION --short=false")
}

func TestRemoteReadsAndNudges(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	first := f.send(a, b, strings.Repeat("x", 13000), "--ask")
	f.now = f.now.Add(time.Second)
	second := f.send(a, b, "second")
	app, q := f.paired()
	pointer := filepath.Join(f.home, "panes", b)
	before, err := os.Stat(pointer)
	if err != nil {
		t.Fatal(err)
	}
	got := f.exchange(app, q, false)
	if after, err := os.Stat(pointer); err != nil || !os.SameFile(before, after) {
		t.Fatal("check rewrote remote membership", err)
	}
	contains(t, got.Out, first, "1 more")
	if !got.Offer || strings.Contains(got.Out, second) {
		t.Fatal(got.Error)
	}
	contains(t, f.exchange(app, q, true).Out, first, "1 more")
	contains(t, f.exchange(app, q, true).Out, second)
	contains(t, f.exchange(app, q, true).Out, "No new")
	q.Arg = first
	// A simultaneous nudge must survive both an explicit reread and a
	// confirmation of a previously unshown message.
	for range 2 {
		c, in, done := f.begin(app)
		json.NewEncoder(c).Encode(q)
		var offer answer
		if err := in.Decode(&offer); err != nil || !offer.Offer {
			t.Fatal(err, offer.Error)
		}
		if err := locked(f.home, func() error {
			s := store{home: f.home, now: f.now}
			if err := s.load(false); err != nil {
				return err
			}
			return s.nudge(s.members[a], s.members[b], io.Discard)
		}); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(c, "printed")
		var end answer
		if err := in.Decode(&end); err != nil || end.Error != "" {
			t.Fatal(err, end)
		}
		<-done
		var msg message
		if err := load(filepath.Join(f.team, folder, "mail", b, first), &msg); err != nil || msg.Shown {
			t.Fatal("nudge consumed", err)
		}
	}
}

func TestUncertainDelivery(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	app, q := f.paired()
	q.Cmd = "send"
	q.Send = sendOptions{ID: newID(), Target: a, Body: "once", Ask: true}
	client, _, done := f.begin(app)
	json.NewEncoder(client).Encode(q)
	client.Close() // lose the answer, then retry the same request
	<-done
	contains(t, f.run(a, "check"), q.Send.ID, "once")
	f.run(a, "join", "renamed")
	again := f.exchange(app, q, false)
	contains(t, again.Out, q.Send.ID, "codex (")
	contains(t, f.run(a, "check"), "No new mail")
	q.Send.Body = "changed"
	contains(t, f.exchange(app, q, false).Error, "already used")
	f.fail(a, "invalid retry ID", "send", "--retry", "../wrong", "--to", a, "--body", "x")
	f.fail(a, "remote sends only", "send", "--retry", q.Send.ID, "--to", a, "--body", "x")
}

func TestWireRejectsInvalidRequests(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	app, q := f.paired()
	for _, change := range []func(*request){
		func(r *request) { r.Version++ }, func(r *request) { r.Cmd = "adopt" }, func(r *request) { r.Cmd = "host-setup" },
		func(r *request) { r.Pane = a }, func(r *request) { r.Pane = c }, func(r *request) { r.Caller.Dir = f.team },
		func(r *request) { r.Cmd = "send"; r.Send = sendOptions{ID: "../x", Target: a, Body: "unsafe"} },
	} {
		bad := q
		change(&bad)
		if got := f.exchange(app, bad, false); got.Error == "" || got.Out != "" {
			t.Fatalf("accepted %#v: %#v", bad, got)
		}
	}
	if err := save(filepath.Join(f.home, "panes", c), pointer{Team: f.team, Host: "third", Left: true}); err != nil {
		t.Fatal(err)
	}
	foreign := q
	foreign.Pane = c
	contains(t, f.exchange(app, foreign, false).Error, "another host")
	for _, cmd := range []string{"check", "leave", "who", "send", "nudge"} {
		bad := q
		bad.Cmd = cmd
		bad.Caller.Started = "different"
		if cmd == "send" {
			bad.Send = sendOptions{Target: a, Body: "bad", ID: newID()}
		}
		if cmd == "nudge" {
			bad.Arg = a
			bad.Send.Target = a
		}
		contains(t, f.exchange(app, bad, false).Error, "not joined")
	}
	client, in, done := f.begin(app)
	body := strings.Repeat("x", maxRequest)
	go func() { fmt.Fprintln(client, body) }()
	var got answer
	if err := in.Decode(&got); err != nil {
		t.Fatal(err)
	}
	<-done
	contains(t, got.Error, "oversized")
	client, in, done = f.begin(app)
	if err := save(filepath.Join(f.home, "panes", b), pointer{Team: f.team, Host: "other", Changed: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	q.Cmd = "leave"
	json.NewEncoder(client).Encode(q)
	if err := in.Decode(&got); err != nil {
		t.Fatal(err)
	}
	<-done
	contains(t, got.Error, "stale")
}

func TestHostChecksGreetingBeforeSending(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ac-wire-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", dir+"/home.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	app := App{Home: dir, Out: io.Discard, Err: io.Discard}
	for _, tc := range []struct {
		g    greeting
		want string
	}{
		{greeting{}, "nothing was sent"}, {greeting{protocol, "wrong"}, "wrong home"}, {greeting{protocol + 1, "pair"}, "protocol mismatch"}, {greeting{protocol, "pair"}, "--retry"},
	} {
		requestRead := make(chan request, 1)
		go func() {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			defer c.Close()
			var got request
			if tc.g.Version != 0 {
				json.NewEncoder(c).Encode(tc.g)
				json.NewDecoder(c).Decode(&got)
			}
			requestRead <- got
		}()
		err := app.callHome("pair", request{Cmd: "send", Send: sendOptions{Body: "private"}})
		if err == nil {
			t.Fatal("silent success")
		}
		contains(t, err.Error(), tc.want)
		got := <-requestRead
		if tc.want == "--retry" {
			if !mailID.MatchString(got.Send.ID) {
				t.Fatal(got)
			}
			contains(t, err.Error(), got.Send.ID)
		} else if got.Cmd != "" {
			t.Fatal("sent before verifying home", got)
		}
	}
}

func TestPinnedRoutesAndOverlap(t *testing.T) {
	f := newFixture(t)
	app := f.app(a, io.Discard)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(base, "Away")
	nested := filepath.Join(away, "sub")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := app.hostSetup([]string{"pair", "add", away}); err != nil {
		t.Fatal(err)
	}
	if err := app.hostSetup([]string{"pair", "add", away}); err != nil {
		t.Fatal("repeating same setup", err)
	}
	if err := app.hostSetup([]string{"pair", "add", nested}); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatal("nested away folder", err)
	}
	alias := filepath.Join(base, "away")
	if sameFolder(alias, away) {
		if err := app.hostSetup([]string{"pair", "add", filepath.Join(alias, "sub")}); err == nil || !strings.Contains(err.Error(), "overlap") {
			t.Error("nested away folder with different case", err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(away, link); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "missing")
	for _, pair := range [][2]string{{away, filepath.Join(link, "sub")}, {missing, filepath.Join(missing, "sub")}} {
		parent, child := pair[0], pair[1]
		if disjoint(parent, []string{child}) == nil || disjoint(child, []string{parent}) == nil {
			t.Errorf("missed overlap between %s and %s", parent, child)
		}
	}
	if _, err := os.Stat(filepath.Join(nested, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("edited refused nested folder", err)
	}
	account, err := filepath.EvalSymlinks(f.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.hostSetup([]string{"pair", "add", account}); err == nil || !strings.Contains(err.Error(), "rex run -c") {
		t.Fatal("home directory", err)
	}
	if _, err := os.Stat(filepath.Join(account, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("edited home directory", err)
	}
	if err := app.setup(nested); err == nil {
		t.Fatal("nested local team allowed")
	}
	if err := app.hostSetup([]string{"pair", "add", f.team}); err == nil {
		t.Fatal("overlap allowed")
	}
	if err := app.hostSetup([]string{"different", "add", away}); err == nil || !strings.Contains(err.Error(), filepath.Join(app.Home, "away.json")) {
		t.Fatal("expected a pairing conflict naming the host file", err)
	}
	q := request{Pane: a, Caller: Agent{PID: 5, Program: "codex", Started: "first"}}
	for _, tc := range []struct{ dir, start, want, launch string }{
		{away, "first", "pair", away}, {f.team, "first", "pair", away}, {f.team, "next", "", f.team}, {away, "next", "", f.team},
	} {
		q.Caller.Dir, q.Caller.Started = tc.dir, tc.start
		if got, err := app.route(&q); err != nil || got != tc.want || q.Caller.Dir != tc.launch {
			t.Fatal(got, q.Caller, err)
		}
	}
	if err := app.hostSetup([]string{"pair", "remove", away}); err != nil {
		t.Fatal(err)
	}
	if err := app.setup(away); err != nil {
		t.Fatal(err)
	}
}

func TestHostScopedScanAndLookup(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	f.send(a, b, "remote")
	f.send(a, c, "local")
	app, _ := f.paired()
	f.now = f.now.Add(4 * time.Second)
	delete(f.r.windows, b)
	for range 2 {
		f.now = f.now.Add(5 * time.Second)
		contains(t, f.run("", "scan"), c)
	}
	f.fail("", "pane gone", "cued", b)
	s := store{home: f.home, now: f.now, host: "other", windows: map[string]string{b: "tab"}}
	if err := s.load(false); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := s.scan(&out, f.now); err != nil {
		t.Fatal(err)
	}
	contains(t, out.String(), b)
	if strings.Contains(out.String(), c) {
		t.Fatal(out.String())
	}
	if err := s.cued(c); err == nil {
		t.Fatal("foreign cue")
	}
	s.members[b].Name = s.members[c].Name
	s.windows = map[string]string{a: "one", c: "one"}
	if dst, err := s.resolve(s.members[a], s.members[c].Name); err != nil || dst.Pane != c {
		t.Fatal(dst, err)
	}
	if err := s.scan(io.Discard, s.now); err != nil {
		t.Fatal(err)
	}
	s.now = s.now.Add(3 * time.Second)
	if err := s.scan(io.Discard, s.now); err != nil {
		t.Fatal(err)
	}
	if s.members[b] != nil || s.members[a] == nil || s.host != app.origin {
		t.Fatal(s.members)
	}
}

func TestRemotePrintFailure(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "not yet printed")
	app, q := f.paired()
	dir, err := os.MkdirTemp("/tmp", "ac-check-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", dir+"/home.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if c, err := ln.Accept(); err == nil {
			app.handle(c)
		}
	}()
	client := App{Home: dir, Out: brokenWriter{}, Err: io.Discard}
	if err := client.callHome("pair", q); err != io.ErrShortWrite {
		t.Fatal(err)
	}
	<-done
	contains(t, f.exchange(app, q, true).Out, "not yet printed")
}

func TestLinkStartDuringStatusProbe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "link.lock")
	reader, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := syscall.Flock(int(reader.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	if running(dir) {
		t.Fatal("shared status probe looked like a running link")
	}
	timer := time.AfterFunc(100*time.Millisecond, func() { reader.Close() })
	defer timer.Stop()
	writer, err := tryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if !running(dir) {
		t.Fatal("exclusive link holder not found")
	}
}

func TestRemoteCopyTimeout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte("#!/bin/sh\nexec /bin/sleep 5.2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := (Client{Server: "unix:///fake"}).run(nil, "cp", "program", ":.local/bin/agentchute-rex"); err != nil {
		t.Fatal(err)
	}
}

func TestLinkHealthyPoll(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	const script = `#!/bin/sh
case "$*" in
 *server.status) echo x >> "$LOG"; echo '{"host_id":"id"}';;
 *"forward ls"*) echo '{"forwards":[{"listen":"there","connect":"'${LOG%/*}'/in","state":"active"}]}';;
 *) exit 1;;
esac`
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	h := host{ID: "id", Home: "pair", Socket: "there"}
	if err := privateDir(h.dir(dir)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOG", filepath.Join(h.dir(dir), "probes"))
	app := App{Home: dir, hosts: hosts{"other": h}, Err: io.Discard}
	if err := app.saveHosts(); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(3100*time.Millisecond, func() { os.Remove(filepath.Join(dir, "hosts.json")) })
	defer stop.Stop()
	if err := app.link("other", h); err != nil {
		t.Fatal(err)
	}
	if got := read(t, os.Getenv("LOG")); got != "x\n" {
		t.Fatalf("extra probes during idle period: %q", got)
	}
}
