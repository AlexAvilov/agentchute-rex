package chute

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	a     = "block:a"
	b     = "block:b"
	c     = "block:c"
	d     = "block:d"
	rules = begin + "\nTeam rules\n" + end + "\n"
)

type fakeRex struct {
	windows map[string]string
	agents  map[string]Agent
	states  map[string]string
	labels  sync.Map
	failed  bool
}

func (r *fakeRex) Windows() (map[string]string, error) {
	if r.failed {
		return nil, errors.New("Rex disconnected")
	}
	return r.windows, nil
}
func (r *fakeRex) Caller(pane string, adopt bool) (Agent, error) {
	agent, ok := r.agents[pane]
	if !ok {
		if adopt {
			return Agent{}, errNoAgent
		}
		return Agent{}, errors.New("not main agent")
	}
	return agent, nil
}
func (r *fakeRex) State(pane string) (string, error) { return r.states[pane], nil }
func (r *fakeRex) Rename(pane, name string) error    { r.labels.Store(pane, name); return nil }

type fixture struct {
	t          *testing.T
	r          *fakeRex
	home, team string
	now        time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GROK_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	t.Setenv("OSC7577_TOKEN", "")
	t.Setenv("AGENTCHUTE_REX_HOME", home)
	team, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRex{windows: map[string]string{a: "one", b: "one", c: "two", d: "three"}, agents: map[string]Agent{}, states: map[string]string{}}
	for pane := range r.windows {
		r.agents[pane] = Agent{Program: "codex", Dir: team}
		r.states[pane] = "idle"
	}
	f := &fixture{t: t, home: home, team: team, r: r, now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	if err := f.app("", io.Discard).setup(team); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) app(pane string, out io.Writer) App {
	return App{Pane: pane, Home: f.home, Rex: f.r, Out: out, Err: io.Discard, Instructions: rules, now: func() time.Time { return f.now }}
}

func (f *fixture) run(pane string, args ...string) string {
	f.t.Helper()
	var out bytes.Buffer
	if err := f.app(pane, &out).Run(args...); err != nil {
		f.t.Fatalf("%s %v: %v", pane, args, err)
	}
	return out.String()
}

func (f *fixture) fail(pane, want string, args ...string) {
	f.t.Helper()
	var out bytes.Buffer
	err := f.app(pane, &out).Run(args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		f.t.Fatalf("%s %v: expected %q, got %v and %q", pane, args, want, err, out.String())
	}
}

func (f *fixture) join(panes ...string) {
	f.t.Helper()
	for _, p := range panes {
		f.run(p, "join")
	}
}

func contains(t *testing.T, got string, items ...string) {
	t.Helper()
	for _, item := range items {
		if !strings.Contains(got, item) {
			t.Fatalf("%q missing in %q", item, got)
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInitExactFolder(t *testing.T) {
	f := newFixture(t)
	sub := filepath.Join(f.team, "nested")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	f.r.agents[a] = Agent{Program: "claude", Dir: sub}
	f.fail(a, "init", "join")
	f.fail(a, "not joined", "check")
	if got := f.run("", "adopt", a); got != "" {
		t.Fatal("adopted a new pane from a parent team", got)
	}
	contains(t, f.run("", "init"), "ready. Updated", "AGENTS.md")
	if got := read(t, filepath.Join(sub, folder, ".gitignore")); got != "*\n" {
		t.Fatal(got)
	}
	file := filepath.Join(sub, "AGENTS.md")
	if got := read(t, file); got != begin+"\nTeam rules\n"+end+"\n" {
		t.Fatal(got)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	out := f.run("", "init")
	if after, err := os.Stat(file); err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("repeat init rewrote AGENTS.md", err)
	}
	contains(t, out, "ready. Checked", "AGENTS.md")
	if strings.Count(read(t, file), begin) != 1 {
		t.Fatal("duplicated enrollment")
	}
	prefix, suffix := "First\r\n", "\r\nLast"
	if err := os.WriteFile(file, []byte(prefix+begin+"\r\nOld\r\n"+end+suffix), 0600); err != nil {
		t.Fatal(err)
	}
	contains(t, f.run("", "init"), "ready. Updated", "AGENTS.md")
	if got := read(t, file); got != prefix+begin+"\r\nTeam rules\r\n"+end+suffix {
		t.Fatal(got)
	}
	if err := os.WriteFile(file, []byte(begin), 0600); err != nil {
		t.Fatal(err)
	}
	f.fail("", "duplicate", "init")
	if got := read(t, file); got != begin {
		t.Fatal(got)
	}
	if err := os.WriteFile(file, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	f.run("", "init")
	contains(t, read(t, file), "prior\n"+begin)
	contains(t, f.run(a, "join"), sub, "claude")
	contains(t, f.run(b, "join"), fmt.Sprintf("Team %q", filepath.Base(f.team)))
	f.fail(a, "no joined", "send", "--to", "codex", "--body", "x")
}

func TestOnlyLocalInitEnrolls(t *testing.T) {
	f := newFixture(t)
	f.join(a)
	copyDir := t.TempDir()
	if err := os.CopyFS(copyDir, os.DirFS(f.team)); err != nil {
		t.Fatal(err)
	}
	f.r.agents[b] = Agent{Program: "codex", Dir: copyDir}
	f.fail(b, "init", "join")
	if got := f.run("", "adopt", b); got != "" {
		t.Fatal(got)
	}
	var warnings bytes.Buffer
	scan := f.app("", io.Discard)
	scan.Err = &warnings
	for _, path := range []string{filepath.Join(f.team, folder), f.team} {
		if err := os.Rename(path, path+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := scan.Run("scan"); err != nil || warnings.Len() > 0 {
			t.Fatal(err, warnings.String())
		}
		if path == f.team {
			read(t, filepath.Join(f.home, "panes", a))
			contains(t, read(t, filepath.Join(f.home, "teams.json")), f.team)
			if err := os.Rename(path+".moved", path); err != nil {
				t.Fatal(err)
			}
			contains(t, f.run(a, "who"), "codex "+a)
			continue
		}
		if _, err := os.Stat(filepath.Join(f.home, "panes", a)); !os.IsNotExist(err) {
			t.Fatal("stale note", err)
		}
		if got := f.run("", "adopt", a); got != "" {
			t.Fatal("recreated a missing team", got)
		}
		if err := f.app("", io.Discard).setup(f.team); err != nil {
			t.Fatal(err)
		}
		contains(t, f.run("", "adopt", a), "joined as codex")
	}
}

func TestLuaString(t *testing.T) {
	for path, want := range map[string]string{
		"/bin/agent chute": "\"/bin/agent chute\"",
		"/x\u00a09":        "\"/x\\194\\1609\"",
		"/x\u2028":         "\"/x\\226\\128\\168\"",
		"/x\"\\\t\r\n":     "\"/x\\034\\092\\009\\013\\010\"",
	} {
		if got := luaString(path); got != want {
			t.Errorf("path %q: got %s, want %s", path, got, want)
		}
	}
}

func TestInitWarnsAndWritesMachineConfig(t *testing.T) {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			path := filepath.Join(f.team, name)
			const old = "<!-- agentchute-enrollment v40 begin -->"
			if err := os.WriteFile(path, []byte(old), 0600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(f.team, "nested")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dir)
			var warnings bytes.Buffer
			app := f.app("", io.Discard)
			app.Err, app.Rules = &warnings, "-- test rules"
			if err := app.Run("init"); err != nil {
				t.Fatal(err)
			}
			contains(t, warnings.String(), path, "same wake line")
			if read(t, path) != old {
				t.Fatal("edited ancestor")
			}
			program, _ := os.Executable()
			want := fmt.Sprintf("rex.exec({ %s, \"wake\" })\n-- test rules\n", luaString(program))
			if got := read(t, filepath.Join(f.home, "rex.lua")); got != want {
				t.Fatal(got)
			}
		})
	}
}

func TestInitWarnsAboutLinkedRulesAndChangedProgram(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(f.team, "CLAUDE.md")
	target := filepath.Join(f.team, "old.md")
	if err := os.WriteFile(target, []byte("notes\n  <!-- agentchute-enrollment v7 begin -->\r\nold\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(f.home, "rex.lua")
	if err := os.WriteFile(config, []byte("-- old rules\nrex.exec({ \"/old/path\", \"wake\" })\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(f.team)
	var warnings, out bytes.Buffer
	app := f.app("", &out)
	app.Err = &warnings
	if err := app.Run("init"); err != nil {
		t.Fatal(err)
	}
	contains(t, warnings.String(), link)
	program, _ := os.Executable()
	contains(t, out.String(), config, program)
	if got := f.run("", "init"); strings.Contains(got, "wake program") {
		t.Fatal(got)
	}
}

func TestInitIgnoresQuotedMarkerAndWarnsForClaude(t *testing.T) {
	f := newFixture(t)
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	initIn := func(dir string) string {
		t.Helper()
		t.Chdir(dir)
		var warnings bytes.Buffer
		app := f.app("", io.Discard)
		app.Err = &warnings
		if err := app.Run("init"); err != nil {
			t.Fatal(err)
		}
		return warnings.String()
	}
	// A note that only quotes the old marker is not an old block.
	write(filepath.Join(f.team, "GEMINI.md"), "The line `<!-- agentchute-enrollment v40 begin -->` is gone.\n<!-- agentchute-enrollment\n")
	if got := initIn(f.team); got != "" {
		t.Fatal(got)
	}
	write(filepath.Join(f.team, "GROK.md"), "<!-- agentchute-enrollment v41 begin -->\n")
	contains(t, initIn(f.team), filepath.Join(f.team, "GROK.md"), "--control-repo FOLDER")
	if err := os.Remove(filepath.Join(f.team, "GROK.md")); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(f.team, "CLAUDE.md")
	write(own, "house rules\n")
	contains(t, initIn(f.team), "Claude Code reads", "may skip", "put the line @AGENTS.md in", own)
	write(own, "house rules\n@AGENTS.md\n")
	if got := initIn(f.team); got != "" {
		t.Fatal(got)
	}

	warn := func(dir string) string {
		t.Helper()
		write(filepath.Join(dir, "AGENTS.md"), "")
		var warnings bytes.Buffer
		app := f.app("", io.Discard)
		app.Err = &warnings
		app.warnClaude(dir)
		return warnings.String()
	}
	silent := func(dir string) {
		t.Helper()
		if got := warn(dir); got != "" {
			t.Fatal(got)
		}
	}
	// A parent's import brings in the parent's AGENTS.md, not this folder's.
	child := filepath.Join(f.team, "a", "b")
	contains(t, warn(child), own, filepath.Join(child, "CLAUDE.md"))
	write(filepath.Join(child, "CLAUDE.local.md"), "@AGENTS.md\n")
	silent(child)
	// A parent may also name this folder's file.
	other := filepath.Join(f.team, "c")
	contains(t, warn(other), own)
	write(own, "@c/AGENTS.md\n")
	silent(other)

	// With no CLAUDE.md here or above, Claude Code reads AGENTS.md by itself.
	lone := t.TempDir()
	silent(lone)
	hidden := filepath.Join(lone, ".claude", "CLAUDE.md")
	write(hidden, "rules\n")
	contains(t, warn(lone), hidden, filepath.Join(lone, "CLAUDE.md"))
	// A folder below sees the same file.
	contains(t, warn(filepath.Join(lone, "sub")), hidden)
	write(hidden, "@../AGENTS.md\n")
	silent(lone)
	if err := os.RemoveAll(filepath.Join(lone, ".claude")); err != nil {
		t.Fatal(err)
	}
	// An import inside a code example is not an import.
	write(filepath.Join(lone, "CLAUDE.md"), "Example:\n```\n@AGENTS.md\n```\n`@AGENTS.md`\n")
	contains(t, warn(lone), "may skip")
	for _, text := range []string{
		"Run `echo @AGENTS.md here` first\n",
		"``` `@AGENTS.md` ``` and `` @AGENTS.md ``\n",
		"````md\n```\n@AGENTS.md\n```\n@AGENTS.md\n````\n",
		"~~~\n```\n@AGENTS.md\n",
	} {
		write(filepath.Join(lone, "CLAUDE.md"), text)
		contains(t, warn(lone), "may skip")
	}
	for _, text := range []string{
		"see @./AGENTS.md\n",
		"`code` then @AGENTS.md and a lone ` tick\r\n",
		"```inline``` @AGENTS.md\n",
		"```\nexample\n```\n\n@AGENTS.md\n",
	} {
		write(filepath.Join(lone, "CLAUDE.md"), text)
		silent(lone)
	}
	// A parent may name a folder with a space in it.
	spaced := filepath.Join(lone, "my team")
	write(filepath.Join(lone, "CLAUDE.md"), "rules\n")
	contains(t, warn(spaced), "may skip")
	write(filepath.Join(lone, "CLAUDE.md"), "@my\\ team/AGENTS.md\n")
	silent(spaced)
	// CLAUDE.md may be a link to AGENTS.md.
	if err := os.Remove(filepath.Join(lone, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(lone, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	silent(lone)

	// The user's own ~/.claude/CLAUDE.md hides nothing, also for a team in the home folder.
	write(filepath.Join(f.home, ".claude", "CLAUDE.md"), "mine\n")
	silent(filepath.Join(f.home, "project"))
	silent(f.home)
	write(filepath.Join(f.home, "CLAUDE.md"), "mine\n")
	contains(t, warn(filepath.Join(f.home, "project")), filepath.Join(f.home, "CLAUDE.md"))
}

func TestWhoAfterAgentQuits(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	if out := f.run(a, "send", "--to", b, "--body", "first"); !strings.HasSuffix(out, "("+b+")\n") {
		t.Fatal(out)
	}
	agent := f.r.agents[b]
	delete(f.r.agents, b)
	contains(t, f.run(a, "who"), b+"  no agent  1 new")
	contains(t, f.run(a, "send", "--to", "codex-2", "--body", "waiting"), "Sent ", b, "no agent in that pane now")
	f.r.agents[b] = agent
	contains(t, f.run(b, "check"), "first", "waiting")
}

func TestBadPointerIsQuietAndExpires(t *testing.T) {
	f := newFixture(t)
	f.join(a)
	path := filepath.Join(f.home, "panes", b)
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, f.now, f.now); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	app := f.app(a, io.Discard)
	app.Err = &warnings
	if err := app.Run("who"); err != nil || warnings.Len() != 0 {
		t.Fatal(err, warnings.String())
	}
	f.scan("[]")
	read(t, path)
	f.now = f.now.Add(retention)
	f.scan("[]")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestStoreAloneIsNotATeam(t *testing.T) {
	f := newFixture(t)
	home := f.home
	f.home = filepath.Join(home, folder)
	f.r.agents[a] = Agent{Program: "codex", Dir: home}
	f.scan("[]")
	f.fail(a, "init", "join")
	if got := f.run("", "adopt", a); got != "" {
		t.Fatal(got)
	}
	f.fail(a, "not joined", "check")
	t.Chdir(home)
	f.run("", "init")
	contains(t, f.run("", "adopt", a), "joined as codex")
}

func TestQuotedFoldersAndGeneratedName(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.team, "line\nbreak")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	f.r.agents[a] = Agent{Program: "codex", Dir: dir, Model: "gpt-.abcdefghijklmnop"}
	for _, out := range []string{f.run("", "init"), f.run(a, "join"), f.run(a, "who"), f.run(a, "leave")} {
		if strings.Count(out, "\n") != 1 || strings.Contains(out, "line\nbreak") {
			t.Fatal(out)
		}
	}
	f.fail(a, "invalid agent name", "join", ".bad")
	contains(t, f.run(a, "join", "again"), fmt.Sprintf("%q", dir))
}

func TestPrivateDirectories(t *testing.T) {
	f := newFixture(t)
	panes := filepath.Join(f.home, "panes")
	if err := os.MkdirAll(panes, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{f.home, panes} {
		if err := os.Chmod(path, 0777); err != nil {
			t.Fatal(err)
		}
	}
	private := func(path string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatal(path, info, err)
		}
	}
	app := f.app("", io.Discard)
	app.Wake = func(home, program string, _ bool, args ...string) error {
		private(home)
		return nil
	}
	if err := app.Run("wake"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.home, 0755); err != nil {
		t.Fatal(err)
	}
	f.join(a)
	private(f.home)
	private(panes)
}

func TestRefuseWritableTeamDirectory(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.team, folder)
	t.Chdir(f.team)
	mode := func(perm os.FileMode) {
		t.Helper()
		if err := os.Chmod(root, perm); err != nil {
			t.Fatal(err)
		}
	}
	mode(0775)
	f.fail("", "writable by others", "init")
	f.fail(a, "writable by others", "join")
	f.fail("", "writable by others", "adopt", b)
	mode(0755)
	f.join(a, b)
	f.send(a, b, "unread")
	mode(0702)
	f.fail(b, "writable by others", "check")
	f.fail(a, "writable by others", "send", "--to", b, "--body", "unsafe")
	other := t.TempDir()
	t.Chdir(other)
	f.run("", "init")
	f.r.agents[c] = Agent{Program: "claude", Dir: other}
	f.r.agents[d] = f.r.agents[c]
	f.join(c, d)
	f.fail(c, "writable by others", "send", "--to", b, "--body", "unsafe")
	f.send(c, d, "safe")
	contains(t, f.run(d, "check"), "safe")
	f.now = f.now.Add(3 * time.Second)
	f.scan("[]")
	if info, err := os.Stat(root); err != nil || info.Mode().Perm() != 0702 {
		t.Fatal(info, err)
	}
	mode(0700)
	f.scan(`[{"pane":"block:b","new":1,"overdue":0,"cues":0}]`)
	contains(t, f.run(b, "check"), "unread")
}

func TestRecheckDirectoriesBeforeReadAndCleanup(t *testing.T) {
	for _, dir := range []string{"team", "mail", filepath.Join("mail", b)} {
		t.Run(dir, func(t *testing.T) {
			f := newFixture(t)
			f.join(a, b)
			id := f.send(a, b, "unread")
			root := filepath.Join(f.team, folder)
			path := filepath.Join(root, dir)
			if err := os.Chmod(path, 0775); err != nil {
				t.Fatal(err)
			}
			f.fail(b, "writable by others", "check")
			if err := os.Chmod(path, 0700); err != nil {
				t.Fatal(err)
			}
			moved := filepath.Join(t.TempDir(), "moved")
			if err := os.Rename(path, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, path); err != nil {
				t.Fatal(err)
			}
			f.fail(b, "must be a directory", "check")
			f.now = f.now.Add(retention)
			f.scan("[]")
			read(t, filepath.Join(root, "mail", b, id))
		})
	}
}

func TestUnavailableTeamCanMoveOrLeave(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c, d)
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(f.team, moved); err != nil {
		t.Fatal(err)
	}
	f.r.agents[a] = Agent{Program: "codex", Dir: moved}
	f.fail(a, "unavailable", "check")
	if err := f.app("", io.Discard).setup(moved); err != nil {
		t.Fatal(err)
	}
	contains(t, f.run(a, "join"), "moved")
	other := t.TempDir()
	if err := f.app("", io.Discard).setup(other); err != nil {
		t.Fatal(err)
	}
	f.r.agents[b] = Agent{Program: "codex", PID: 1000001, Dir: other}
	f.r.agents[c] = f.r.agents[b]
	contains(t, f.run("", "adopt", b), "joined as codex")
	contains(t, f.run(c, "join", "new"), "as new.")
	f.send(b, c, "hello")
	contains(t, f.run(c, "check"), "hello")
	f.fail(b, "unavailable", "send", "--to", d, "--body", "wait")
	contains(t, f.run(d, "leave"), "Left team")
	if err := os.Rename(moved, f.team); err != nil {
		t.Fatal(err)
	}
	f.fail(d, "unless a person asks", "join")
	contains(t, f.run(d, "join", "back"), "as back.")
}

func TestRestartInSeparateRepository(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	repo := filepath.Join(f.team, "rex")
	sub := filepath.Join(repo, "sub")
	for _, dir := range []string{filepath.Join(repo, ".git"), sub} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for pane, dir := range map[string]string{a: repo, b: sub} {
		f.r.agents[pane] = Agent{Program: "codex", PID: 1000001, Dir: dir}
		f.fail(pane, "not joined", "check")
		f.fail(c, "gone", "send", "--to", pane, "--body", "no")
	}
}

func TestRestartBesideTeamLogsOnce(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	sibling := t.TempDir()
	for _, pane := range []string{a, b} {
		f.r.agents[pane] = Agent{Program: "codex", PID: 1000001, Dir: sibling}
		if pane == b {
			f.fail(b, "init", "join")
			f.fail(c, "gone", "send", "--to", b, "--body", "no")
			f.scan("[]")
		}
		out := f.run("", "adopt", pane)
		contains(t, out, f.team, sibling, "outside")
		if strings.Count(out, "\n") != 1 || f.run("", "adopt", pane) != "" {
			t.Fatal(out)
		}
		f.fail(pane, "not joined", "who")
	}
}

func TestRestartInsideWorktree(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.team, ".tmp", "worktrees", "one")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.team, ".git", "worktrees", "one"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.team, ".git", "worktrees", "one", "gitdir"), []byte(filepath.Join(dir, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: ../../../.git/worktrees/one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.run(a, "join", "worker")
	f.join(b)
	f.send(b, a, "before restart")
	f.r.agents[a] = Agent{Program: "codex", PID: 1000001, Dir: dir}
	f.run("", "adopt", a)
	contains(t, f.run(b, "who"), "worker "+a)
	contains(t, f.run(a, "check"), "before restart")
	f.r.agents[c] = f.r.agents[a]
	f.fail(c, "not joined", "who")
	f.r.agents[b] = f.r.agents[a]
	contains(t, f.run(b, "who"), "worker "+a)
	f.r.agents[b] = Agent{Program: "grok", PID: 1000002, Dir: dir}
	f.fail(b, "not joined", "who")
	f.run(a, "leave")
	f.r.agents[a] = Agent{Program: "codex", PID: 1000002, Dir: dir}
	f.fail(a, "not joined", "check")
}

func TestRestartMovesOnlyToExactTeam(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	sub := filepath.Join(f.team, "other")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	f.r.agents[a] = Agent{Program: "grok", PID: 1000001, Dir: sub}
	f.fail(a, "not joined", "who")
	if err := f.app("", io.Discard).setup(sub); err != nil {
		t.Fatal(err)
	}
	f.r.agents[b] = Agent{Program: "codex", PID: 1000002, Dir: sub}
	contains(t, f.run(b, "who"), "codex "+b)
	contains(t, f.run(a, "who"), "codex "+b, "grok "+a)
}

func TestTeamFolderSpelling(t *testing.T) {
	for _, alias := range []string{"CAFÉ", "Cafe\u0301"} {
		t.Run(alias, func(t *testing.T) {
			f := newFixture(t)
			dir := filepath.Join(f.team, "Café")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(f.team, alias)
			if _, err := os.Stat(other); os.IsNotExist(err) {
				t.Skip("distinct names on this filesystem")
			}
			if err := f.app("", io.Discard).setup(other); err != nil {
				t.Fatal(err)
			}
			f.r.agents[a] = Agent{Program: "codex", Dir: dir}
			contains(t, f.run(a, "join"), fmt.Sprintf("Team %q", alias))
			if err := f.app("", io.Discard).setup(dir); err != nil {
				t.Fatal(err)
			}
			var teams []string
			if err := load(filepath.Join(f.home, "teams.json"), &teams); err != nil || len(teams) != 2 {
				t.Fatal(teams, err)
			}
		})
	}
}

func TestCommandRenewsMembershipBeforeRest(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(b, a, "waiting")
	f.r.states[a] = "working"
	for i, args := range [][]string{{"check"}, {"send", "--to", b, "--body", "reply"}, {"who"}, {"leave"}} {
		f.r.agents[a] = Agent{Program: "codex", Dir: f.team, PID: 1000001 + i}
		contains(t, f.run(a, args...), []string{"waiting", "Sent", "codex " + a, "Left team"}[i])
	}
	contains(t, f.run(b, "check"), "reply")
	f.fail(a, "not joined", "check")
}

func TestProgramChangeRespectsNamedPane(t *testing.T) {
	f := newFixture(t)
	f.join(a)
	f.run(b, "join", "chosen")
	for _, pane := range []string{a, b} {
		f.r.agents[pane] = Agent{Program: "grok", Dir: f.team, PID: 1000001}
		f.run("", "adopt", pane)
	}
	contains(t, f.run(b, "who"), "grok "+a, "chosen "+b)
	if name, _ := f.r.labels.Load(a); name != "grok" {
		t.Fatal(name)
	}
}

func TestInitRepairsBrokenTeamList(t *testing.T) {
	f := newFixture(t)
	t.Chdir(f.team)
	path := filepath.Join(f.home, "teams.json")
	for _, bad := range []string{"", "[", "null", "{}"} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		f.fail("", path, "scan")
		f.run("", "init")
		contains(t, f.run(a, "join"), f.team)
	}
}

func TestNewForegroundAgent(t *testing.T) {
	for _, verb := range []string{"join", "adopt"} {
		t.Run(verb, func(t *testing.T) {
			f := newFixture(t)
			start := func(pid int, dir string) {
				f.r.agents[a] = Agent{Program: "grok", PID: pid, Dir: dir}
			}
			join := func() {
				if verb == "adopt" {
					f.run("", "adopt", a)
				} else {
					f.join(a)
				}
			}
			start(1000001, f.team)
			f.run(a, "join", "chosen")
			f.join(b)
			f.send(b, a, "old mail")
			start(1000002, f.team)
			join()
			contains(t, f.run(a, "who"), "chosen "+a, "1 new")
			other := t.TempDir()
			t.Chdir(other)
			f.run("", "init")
			start(1000002, other)
			join()
			contains(t, f.run(a, "who"), "chosen "+a, "1 new")
			start(1000003, other)
			join()
			contains(t, f.run(a, "who"), "grok "+a, "0 new")
			contains(t, f.run(a, "check"), "No new mail.")
			f.fail(b, "no joined", "send", "--to", "chosen", "--body", "old")
			start(1000004, t.TempDir())
			if verb == "join" {
				f.fail(a, "init", "join")
			} else {
				join()
			}
			f.fail(a, "not joined", "check")
			f.fail(b, "gone", "send", "--to", a, "--body", "no")
			start(1000005, other)
			join()
			f.run(a, "leave")
			start(1000006, f.team)
			f.run("", "adopt", a)
			f.fail(a, "unless a person asks", "join")
		})
	}
}

func TestJoinTracksPaneNotToolDirectory(t *testing.T) {
	f := newFixture(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(f.team, alias); err != nil {
		t.Fatal(err)
	}
	f.r.agents[a] = Agent{Program: "claude", Dir: alias, Model: "opus", Effort: "xhigh"}
	contains(t, f.run(a, "join"), "opus-xhigh", f.team)
	if got, _ := f.r.labels.Load(a); got != "opus-xhigh" {
		t.Fatal(got)
	}
	f.r.agents[a] = Agent{Program: "claude", Dir: t.TempDir(), Model: "other"}
	f.r.windows[a] = "moved"
	contains(t, f.run(a, "join"), "opus-xhigh", f.team)
	contains(t, f.run(a, "join", "reviewer"), "reviewer", f.team)
	contains(t, f.run(b, "join"), "reviewer", "codex")
	f.run(b, "send", "--to", "reviewer", "--body", "same team")
	contains(t, f.run(a, "check"), "same team")
	delete(f.r.agents, a)
	f.fail(a, "not main", "check")
	f.fail(a, "not main", "join", "helper")
	f.r.agents[a] = Agent{Program: "claude", Dir: f.team}
	contains(t, f.run(a, "leave"), "unless a person asks")
	f.fail(a, "unless a person asks", "join")
	f.fail(a, "not joined", "check")
	f.fail(b, "gone", "send", "--to", a, "--body", "no")
	contains(t, f.run(a, "join", "again"), "again")
}

func TestNames(t *testing.T) {
	f := newFixture(t)
	contains(t, f.run(a, "join"), "as codex.")
	contains(t, f.run(b, "join"), "as codex-2.")
	f.r.agents[c] = Agent{Program: "codex", Dir: f.team, Model: "gpt-6.3-astra", Effort: "xhigh"}
	f.r.agents[d] = Agent{Program: "codex", Dir: f.team, Effort: "high"}
	contains(t, f.run(c, "join"), "as astra-xhigh.")
	contains(t, f.run(d, "join"), "as codex-high.")
	delete(f.r.windows, a)
	f.r.windows["block:e"] = "one"
	f.r.agents["block:e"] = Agent{Program: "codex", Dir: f.team}
	contains(t, f.run("block:e", "join"), "as codex-3.")
	f.scan("[]")
	f.now = f.now.Add(5 * time.Second)
	f.scan("[]")
	f.r.windows["block:f"] = "one"
	f.r.agents["block:f"] = Agent{Program: "codex", Dir: f.team}
	contains(t, f.run("block:f", "join"), "as codex.")
}

func TestAutomaticNames(t *testing.T) {
	for _, tt := range []struct{ program, model, effort, want string }{
		{"codex", "gpt-6.3-astra", "xhigh", "astra-xhigh"},
		{"claude", "fable", "high", "fable-high"},
		{"claude", "haiku", "", "claude-haiku"},
		{"grok", "grok-4.7", "high", "grok-4.7-high"},
		{"grok", "grok-4.7", "", "grok-4.7"},
		{"antigravity", "Gemini Carbon", "high", "agy-carbon-high"},
		{"claude", "claude-fable-5-2", "", "claude-fable-5-2"},
		{"codex", "codex-mini", "xhigh", "codex-mini-xhigh"},
	} {
		agent := Agent{Program: tt.program, Model: tt.model, Effort: tt.effort}
		if got := automatic(agent); got != tt.want {
			t.Errorf("%+v: got %q, want %q", agent, got, tt.want)
		}
	}
}

func TestConcurrentJoins(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for pane := range f.r.windows {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- f.app(pane, io.Discard).Run("join") }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	f.r.labels.Range(func(_, name any) bool { names = append(names, fmt.Sprint(name)); return true })
	slices.Sort(names)
	if strings.Join(names, ",") != "codex,codex-2,codex-3,codex-4" {
		t.Fatal(names)
	}
}

func TestDuplicateNames(t *testing.T) {
	f := newFixture(t)
	for _, pane := range []string{a, b, c} {
		f.run(pane, "join", "dev")
	}
	contains(t, f.run(a, "send", "--to", "dev", "--body", "hello"), b)
	f.r.windows[a] = "other"
	f.fail(a, b+", "+c, "send", "--to", "dev", "--body", "no")
	f.r.windows[a] = "one"
	f.r.windows[c] = "one"
	f.fail(a, "ambiguous", "send", "--to", "dev", "--body", "no")
	delete(f.r.windows, b)
	f.fail(a, "ambiguous", "send", "--to", "dev", "--body", "moving same tab")
	f.r.windows[c] = "another"
	f.fail(a, "ambiguous", "send", "--to", "dev", "--body", "during move")
	f.scan("[]")
	f.fail(a, b+", "+c, "send", "--to", "dev", "--body", "still moving")
	contains(t, f.run(a, "who"), "dev "+b)
	contains(t, f.run(c, "check"), "No new mail.")
	f.now = f.now.Add(5 * time.Second)
	f.scan("[]")
	contains(t, f.run(a, "send", "--to", "dev", "--body", "ok"), c)
	f.run(c, "leave")
	f.fail(a, "no other joined", "send", "--to", "dev", "--body", "self")
}

func TestWakeJoinsOnlyNewIdleAgentsInTeamFolder(t *testing.T) {
	f := newFixture(t)
	f.r.agents[b] = Agent{Program: "grok", Dir: f.team}
	f.r.agents[c] = Agent{Program: "grok", Dir: t.TempDir()}
	f.r.agents[d] = Agent{Program: "grok", Dir: f.team}
	f.fail(a, "wake script", "adopt", b)
	f.fail("", "Rex pane", "adopt", "bad")
	f.r.states[a] = "working"
	for _, id := range []string{a, c} {
		if got := f.run("", "adopt", id); got != "" {
			t.Fatal(got)
		}
		if _, err := os.Stat(filepath.Join(f.home, "panes", id)); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if got := f.run("", "adopt", b); got != "joined as grok\n" {
		t.Fatal(got)
	}
	if name, _ := f.r.labels.Load(b); name != "grok" {
		t.Fatal(name)
	}
	if got := f.run("", "adopt", d); got != "joined as grok-2\n" {
		t.Fatal(got)
	}
	f.run(b, "join", "chosen")
	if got := f.run("", "adopt", b); got != "" {
		t.Fatal(got)
	}
	contains(t, f.run(d, "who"), "chosen "+b)
	f.run(b, "leave")
	if got := f.run("", "adopt", b); got != "" {
		t.Fatal(got)
	}
	f.fail(b, "not joined", "who")
	f.fail(b, "unless a person asks", "join")
}

func TestAdoptAllProviders(t *testing.T) {
	f := newFixture(t)
	for _, p := range []struct{ pane, program, name string }{
		{a, "codex", "codex"}, {b, "claude", "claude"}, {c, "antigravity", "agy"}, {d, "grok", "grok"},
	} {
		f.r.agents[p.pane] = Agent{Program: p.program, Dir: f.team}
		for _, state := range []string{"", "unknown", "blocked", "error", "working"} {
			f.r.states[p.pane] = state
			if got := f.run("", "adopt", p.pane); got != "" {
				t.Fatal(state, got)
			}
		}
		f.r.states[p.pane] = "done"
		if got := f.run("", "adopt", p.pane); got != "joined as "+p.name+"\n" {
			t.Fatal(got)
		}
		if got := f.run("", "adopt", p.pane); got != "" {
			t.Fatal(got)
		}
	}
}

func TestConfigNames(t *testing.T) {
	f := newFixture(t)
	config := func(dir, data string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config(filepath.Join(f.home, ".codex"), `model = "gpt-6.3-astra" # user choice
model_reasoning_effort='xhigh'
[profiles.dev]
model = "other"
`)
	config(filepath.Join(f.home, ".grok"), `default = "other"
[models]
default = 'grok-4.7'
default_reasoning_effort = "high"
[other]
default_reasoning_effort = "wrong"
`)
	f.r.agents[c] = Agent{Program: "grok", Dir: f.team}
	f.r.agents[d] = f.r.agents[c]
	contains(t, f.run(a, "join"), "as astra-xhigh.")
	contains(t, f.run("", "adopt", b), "joined as astra-xhigh-2\n")
	contains(t, f.run("", "adopt", c), "joined as grok-4.7-high\n")
	contains(t, f.run(d, "join"), "as grok-4.7-high-2.")
	for p, effort := range map[string]string{a: "xhigh", c: "high"} {
		agent := f.r.agents[p]
		agent.nameDefaults()
		agent.startFlags([]string{agent.Program, "-m", "mini"})
		if agent.Model != "mini" || agent.Effort != effort {
			t.Fatal(agent)
		}
	}
	custom := t.TempDir()
	t.Setenv("CODEX_HOME", custom)
	config(custom, "model = 'small'\nmodel_reasoning_effort = false\n")
	contains(t, f.run(b, "join"), "as astra-xhigh-2.")
	f.run(a, "leave")
	contains(t, f.run(a, "join", "chosen"), "as chosen.")
	agent := f.r.agents[a]
	agent.nameDefaults()
	if got := automatic(agent); got != "codex-small" {
		t.Fatal(got)
	}
}

func TestAntigravityNames(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	settings := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.r.agents[a] = Agent{Program: "antigravity", Dir: f.team}
	f.r.agents[b] = f.r.agents[a]
	settings(`{"model":"Orchestrator (Neon)","orchestrator":{"planner":"Gemini Carbon (High)","executor":"Gemini Neon (XHigh)"}}`)
	contains(t, f.run("", "adopt", a), "joined as agy-carbon-high\n")
	agent := f.r.agents[a]
	agent.nameDefaults()
	agent.startFlags([]string{"agy", "--model", "Gemini Neon"})
	if got := automatic(agent); got != "agy-neon-high" {
		t.Fatal(got)
	}
	settings(`{"model":"Gemini Neon (XHigh)","orchestrator":{"planner":"Gemini Carbon (High)"}}`)
	contains(t, f.run(b, "join"), "as agy-neon-xhigh.")
	contains(t, f.run(a, "join"), "as agy-carbon-high.")
	agent.nameDefaults()
	agent.startFlags([]string{"agy", "--effort=low"})
	if got := automatic(agent); got != "agy-neon-low" {
		t.Fatal(got)
	}
}

func TestRestartStopsAtNestedBoundaries(t *testing.T) {
	for _, kind := range []string{"submodule", "unrelated-worktree", "intervening-team"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			f.join(a, b)
			f.send(b, a, "old mail")
			sub := filepath.Join(f.team, "sub")
			dir := filepath.Join(sub, "src")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if kind == "intervening-team" {
				if err := f.app("", io.Discard).setup(sub); err != nil {
					t.Fatal(err)
				}
			} else {
				target := filepath.Join(f.team, ".git", "modules", "sub")
				if kind == "unrelated-worktree" {
					target = filepath.Join(t.TempDir(), ".git", "worktrees", "sub")
				}
				if err := os.MkdirAll(target, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: "+target+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			f.r.agents[a] = Agent{Program: "codex", PID: 1000002, Dir: dir}
			f.now = f.now.Add(4 * time.Second)
			f.run("", "adopt", a)
			if got := f.run("", "ready", a); got != "0\n" {
				t.Fatal("wrong agent ready", got)
			}
			f.fail(a, "not joined", "check")
		})
	}
}

func TestGrokRestoresOnlyItsOwnWorktree(t *testing.T) {
	f := newFixture(t)
	t.Setenv("GROK_HOME", "")
	for _, name := range []string{"one", "two"} {
		dir := filepath.Join(f.home, ".grok", "worktrees", "project", name)
		target := filepath.Join(f.team, ".git", "worktrees", name)
		for _, path := range []string{dir, target} {
			if err := os.MkdirAll(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+target+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "gitdir"), []byte(filepath.Join(dir, ".git")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(f.home, ".grok", "worktrees", "project", "one")
	f.r.agents[a] = Agent{Program: "grok", Dir: f.team, Cwd: dir, PID: 1000002}
	f.run(a, "join", "reviewer")
	f.join(b)
	f.send(b, a, "for grok")
	f.r.agents[a] = Agent{Program: "grok", Dir: dir, Cwd: dir, PID: 1000003}
	f.run("", "adopt", a)
	contains(t, f.run(a, "check"), "for grok")
	contains(t, f.run(b, "who"), "reviewer "+a)
	f.r.agents[c] = f.r.agents[a]
	f.fail(c, "not joined", "check")
	// On restart, a peer may be first to see Grok in a subdirectory.
	sub := filepath.Join(dir, "src")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	f.r.agents[a] = Agent{Program: "grok", Dir: sub, Cwd: sub, PID: 1000005}
	f.send(b, a, "before adopt")
	contains(t, f.run(a, "check"), "before adopt")
	if err := os.Mkdir(filepath.Join(sub, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	f.r.agents[a] = Agent{Program: "grok", Dir: sub, Cwd: sub, PID: 1000006}
	f.fail(b, "changed teams", "send", "--to", a, "--body", "nested repo")
	other := filepath.Join(filepath.Dir(dir), "two")
	f.r.agents[a] = Agent{Program: "grok", Dir: other, Cwd: other, PID: 1000004}
	f.fail(a, "not joined", "check")
}

func TestProcessIDReuse(t *testing.T) {
	f := newFixture(t)
	f.r.agents[a] = Agent{Program: "codex", PID: 1000001, Started: "before", Dir: f.team}
	f.join(a, b)
	f.send(b, a, "team A")
	f.now = f.now.Add(4 * time.Second)
	other := t.TempDir()
	if err := f.app("", io.Discard).setup(other); err != nil {
		t.Fatal(err)
	}
	f.r.agents[a] = Agent{Program: "codex", PID: 1000001, Started: "after", Dir: other}
	if got := f.run("", "ready", a); got != "0\n" {
		t.Fatal(got)
	}
	contains(t, f.run(a, "check"), "No new mail.")
	f.fail(b, "no joined", "send", "--to", "codex", "--body", "old")
}

type heldStatus struct {
	*fakeRex
	reached, resume chan struct{}
}

func (r *heldStatus) State(pane string) (string, error) {
	close(r.reached)
	<-r.resume
	return r.fakeRex.State(pane)
}

func TestAdoptDoesNotUndoNewerJoin(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	other := t.TempDir()
	if err := f.app("", io.Discard).setup(other); err != nil {
		t.Fatal(err)
	}
	r := &heldStatus{f.r, make(chan struct{}), make(chan struct{})}
	old := f.app("", io.Discard)
	old.Rex = r
	done := make(chan error, 1)
	go func() { done <- old.Run("adopt", a) }()
	<-r.reached
	f.r.agents[a] = Agent{Program: "codex", PID: 1000004, Dir: other}
	f.run(a, "join", "newname")
	close(r.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	contains(t, read(t, filepath.Join(f.home, "panes", a)), other)
	contains(t, f.run(a, "who"), "newname "+a)
}

func TestOrchestratorWithoutPlanner(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"model":"Orchestrator (Neon)"}`), 0600); err != nil {
		t.Fatal(err)
	}
	f.r.agents[a] = Agent{Program: "antigravity", Dir: f.team}
	contains(t, f.run(a, "join"), "Joined as agy-neon.")
}

func TestSetupWarnsAboutMovedMail(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "old mail")
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(f.team, moved); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	app := f.app("", io.Discard)
	app.Err = &warnings
	if err := app.setup(moved); err != nil {
		t.Fatal(err)
	}
	contains(t, warnings.String(), "original team path")
	f.r.agents[b] = Agent{Program: "codex", Dir: moved, PID: 1000010}
	contains(t, f.run(b, "check"), "No new mail.")
}
