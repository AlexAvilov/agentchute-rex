package chute

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// Check the CLI boundary without a Rex installation or access to a real server.
func TestClient(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENTCHUTE_REX_HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("FRONT", strconv.Itoa(os.Getppid()))
	t.Setenv("FAIL_SESSION", "")
	const rex = `#!/bin/sh
[ "$1" = --autostart=false ] && [ "$2" = -S ] && [ "$3" = unix:///fake ] || exit 2
shift 3
case "$*" in
  "ls --json") echo '{"sessions":[{"session_id":"s1"},{"session_id":"s2"}]}' ;;
  "block ls -s s1 --json") echo '{"blocks":[{"block_id":"block:a","window_id":"one"}]}' ;;
  "block ls -s s2 --json")
    case "$FAIL_SESSION" in
      failed) exit 3 ;;
      incomplete) echo '{}'; exit 0 ;;
    esac
    echo '{"blocks":[{"block_id":"block:b","window_id":"two"}]}' ;;
  "block call -s block:a -b block:a process")
    echo '{"foreground":{"name":"claude","cwd":"/tools","pid":'"$FRONT"'},"ancestors":[{"name":"-fish","cwd":"/launch folder"},{"name":"login","cwd":"/"}]}' ;;
  "block call -s block:b -b block:b process")
    echo '{"foreground":{"name":"node","script":"/bin/agy","cwd":"/team","pid":'"$FRONT"'}}' ;;
  "block call -s block:"[efnoquv]" -b block:"[efnoquv]" process") echo '{"foreground":{"name":"claude","cwd":"/team","pid":'"$FRONT"'}}' ;;
  "block call -s block:c -b block:c process") echo '{"foreground":{"name":"zsh","pid":11}}' ;;
  "block call -s block:a -b block:a program_status") echo '{"records":[{"state":"idle"},{"id":"child","state":"blocked"}]}' ;;
  "block call -s block:b -b block:b program_status") echo '{"records":[{"id":"child","state":"done"}]}' ;;
  "block call -s block:c -b block:c program_status") echo '{"records":[{"state":"done"}]}' ;;
  "block call -s block:d -b block:d program_status") echo '{"records":[{"state":"error"},{"id":"child","state":"working"}]}' ;;
  "block call -s block:e -b block:e program_status") echo '{"records":[{"state":"working","app":"claude-code","owner":{"pid":'"$FRONT"'},"msg":"1 shell still running"},{"id":"bg","state":"working","app":"claude-code"}]}' ;;
  "block call -s block:f -b block:f program_status") echo '{"records":[{"state":"working","app":"claude-code","owner":{"pid":'"$FRONT"'},"msg":"2 shells still running"},{"id":"one","state":"working"},{"id":"two","state":"working"}]}' ;;
  "block call -s block:g -b block:g program_status") echo '{"records":[{"state":"working","app":"claude-code","msg":"Running the tests"},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:h -b block:h program_status") echo '{"records":[{"state":"working","app":"claude-code","msg":"1 shell still running"}]}' ;;
  "block call -s block:i -b block:i program_status") echo '{"records":[{"state":"working","app":"codex","msg":"1 shell still running"},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:j -b block:j program_status") echo '{"records":[{"state":"working","app":"claude-code","msg":"1 shell still running"},{"id":"bg","state":"blocked"}]}' ;;
  "block call -s block:k -b block:k program_status") echo '{"records":[{"state":"working","app":"claude-code","msg":"1 shell still running, more"},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:l -b block:l program_status") echo '{"records":[{"state":"idle","app":"zsh"},{"state":"working","app":"claude-code","msg":"1 shell still running"},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:n -b block:n program_status") echo '{"records":[{"state":"done","app":"claude-code","owner":{"pid":'"$FRONT"'}},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:o -b block:o program_status") echo '{"records":[{"state":"idle","app":"claude-code","owner":{"pid":'"$FRONT"'}},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:p -b block:p program_status") echo '{"records":[{"state":"done","app":"codex"},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:q -b block:q program_status") echo '{"records":[{"state":"working","app":"claude-code","owner":{"pid":'"$FRONT"'},"msg":"1 shell, 1 monitor still running"},{"id":"one","state":"working"},{"id":"two","state":"working"}]}' ;;
  "block call -s block:r -b block:r program_status") echo '{"records":[{"state":"working","app":"claude-code","msg":"1 shell, 1 agent still running"},{"id":"one","state":"working"},{"id":"two","state":"working"}]}' ;;
  "block call -s block:s -b block:s program_status") echo '{"records":[{"state":"done","app":"claude-code"},{"id":"bg","state":"blocked"}]}' ;;
  "block call -s block:t -b block:t program_status") echo '{"records":[{"state":"idle","app":"zsh"},{"state":"done","app":"claude-code"},{"id":"bg","state":"working"}]}' ;;
  "block call -s block:m -b block:m program_status") echo '{"records":[{"state":"working","app":"cargo"},{"state":"done","app":"claude-code"}]}' ;;
  "block call -s block:u -b block:u program_status") echo '{"records":[{"state":"done","app":"claude-code","owner":{"pid":'"$$"'}}]}' ;;
  "block call -s block:v -b block:v program_status") echo '{"records":[{"state":"idle","app":"cargo","owner":{"pid":'"$FRONT"'}}]}' ;;
  "block rename -s block:a block:a claude") exit 0 ;;
  *) exit 1 ;;
esac
`
	const ps = "#!/bin/sh\nexit 1\n"
	for file, script := range map[string]string{"rex": rex, "ps": ps} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	client := Client{Server: "unix:///fake"}
	t.Run("remote PID cannot be looked up locally", func(t *testing.T) {
		t.Setenv("FRONT", "2000000000")
		remote := client
		remote.Remote = true
		if front, err := remote.Caller(a, true); err != nil || front.Program != "claude" || front.Dir != "/launch folder" || front.Started != "" {
			t.Fatal(front, err)
		}
		if state, err := remote.State("block:n"); err != nil || state != "done" {
			t.Fatal(state, err)
		}
	})
	windows, err := client.Windows()
	if err != nil || len(windows) != 2 || windows[a] != "one" || windows[b] != "two" {
		t.Fatal(windows, err)
	}
	for _, fail := range []string{"failed", "incomplete"} {
		t.Setenv("FAIL_SESSION", fail)
		if windows, err := client.Windows(); err == nil || windows != nil {
			t.Fatal("partial snapshot", windows, err)
		}
	}
	caller, err := client.Caller(a, false)
	if err != nil || caller.Started == "" || caller != (Agent{Program: "claude", Dir: "/launch folder", Cwd: "/tools", PID: os.Getppid(), Started: caller.Started}) {
		t.Fatal(caller, err)
	}
	if err := client.Rename(a, automatic(caller)); err != nil {
		t.Fatal(err)
	}
	caller, err = client.Caller(b, false)
	if err != nil || caller.Dir != "/team" || caller.Program != "antigravity" {
		t.Fatal(caller, err)
	}
	if _, err := client.Caller(c, false); err == nil {
		t.Fatal("shell allowed")
	}
	var out bytes.Buffer
	app := App{Home: dir, Rex: client, Out: &out}
	if err := app.Run("adopt", c); err != nil || out.Len() != 0 {
		t.Fatal("retried a shell", err, out.String())
	}
	if err := app.Run("ready", c); err != nil || out.String() != "0\n" {
		t.Fatal("shell ready", err, out.String())
	}
	if err := app.Run("adopt", d); err == nil {
		t.Fatal("ignored Rex failure")
	}
	if err := verifyCaller(os.Getpid(), os.Getppid()); err != nil {
		t.Fatal("test program should reach real parent without PATH ps", err)
	}
	for id, want := range map[string]string{a: "blocked", b: "unknown", c: "unknown", d: "error", "block:u": "unknown", "block:v": "unknown"} {
		if state, err := client.State(id); err != nil || state != want {
			t.Error(id, state, err)
		}
	}
	// A Claude Code whose turn has ended with commands still in the background is at rest.
	for id, want := range map[string]string{
		"block:e": "done", "block:f": "done", // one and two background commands
		"block:g": "working",                 // in a turn, with a background command
		"block:h": "working",                 // the text without a background command
		"block:i": "working",                 // the text from another agent
		"block:j": "blocked",                 // a background record that is blocked
		"block:k": "working",                 // not exactly the text
		"block:l": "working",                 // the text, and another program in the pane reports too
		"block:n": "done", "block:o": "idle", // the turn has ended, a background command still runs
		"block:p": "working", // the same picture from another agent
		"block:q": "done",    // a shell and a monitor
		"block:r": "working", // a word that is not known
		"block:s": "blocked", // the turn has ended, a background record is blocked
		"block:t": "working", // the turn has ended, and another program in the pane reports too
		"block:m": "working", // another program in the pane works
	} {
		if state, err := client.State(id); err != nil || state != want {
			t.Error(id, state, err)
		}
	}
}

func TestGrokReport(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	const token = "dummy-token-replace-me"
	const want = "\x1b]7577;pid=1234:time=1795543200:argv=Z3Jvaw==,LS1yZXN1bWU=," +
		"MDAwMDAwMDAtMDAwMC00MDAwLTgwMDAtMDAwMDAwMDAwMDAx:cwd=L3RtcC90ZWFtIG5hbWU=:" +
		"mac=3d0004a3a049bc312144f4283602cdc9ebfcb08471c00ae5a8106ee650c454e0\x1b\\"
	if got := resumeFrame(1234, 1795543200, [3]string{"grok", "--resume", id}, "/tmp/team name", token); got != want {
		t.Fatalf("unexpected OSC 7577 frame %q", got)
	}
	f := newFixture(t)
	f.r.agents[a] = Agent{Program: "grok", PID: os.Getpid(), Dir: f.team}
	t.Setenv("GROK_SESSION_ID", "--other-option")
	t.Setenv("OSC7577_TOKEN", token)
	var out, warnings bytes.Buffer
	app := f.app(a, &out)
	app.Err = &warnings
	if err := app.Run("join"); err != nil {
		t.Fatal(err)
	}
	if warnings.Len() != 0 {
		t.Fatal("attempted report for invalid ID", warnings.String())
	}
	if _, ok := os.LookupEnv("OSC7577_TOKEN"); ok {
		t.Fatal("report token retained")
	}
}

func TestGrokMainSessionOnly(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000002"
	const cwd = "/work/a b+é"
	agent := Agent{Program: "grok", Dir: cwd}
	t.Setenv("GROK_SESSION_ID", id)
	t.Setenv("HOME", t.TempDir())
	for _, root := range []string{"", t.TempDir()} {
		t.Setenv("GROK_HOME", root)
		if root == "" {
			root = filepath.Join(os.Getenv("HOME"), ".grok")
		}
		dir := filepath.Join(root, "sessions", "%2Fwork%2Fa%20b%2B%C3%A9", id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if agent.resumeCommand()[2] != "" {
			t.Fatal("missing summary")
		}
		info := fmt.Sprintf(`"info":{"id":%q,"cwd":%q}`, id, cwd)
		for _, data := range []string{"{", "{}", `{"session_kind":"subagent",` + info + "}",
			`{"session_kind":"subagent_resume",` + info + "}", "{" + info + "}"} {
			if err := os.WriteFile(filepath.Join(dir, "summary.json"), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			main := data == "{"+info+"}"
			if got := agent.resumeCommand(); (got == [3]string{"grok", "--resume", id}) != main {
				t.Fatal(data, got)
			}
		}
	}
}

func TestReportOnMailCommands(t *testing.T) {
	f := newFixture(t)
	f.join(b)
	f.r.agents[a] = Agent{Program: "antigravity", PID: 1000001, Dir: f.team}
	t.Setenv("ANTIGRAVITY_ROOT_CONVERSATION_ID", "")
	t.Setenv("ANTIGRAVITY_PARENT_CONVERSATION_ID", "")
	for i, args := range [][]string{{"join"}, {"check"}, {"send", "--to", b, "--body", "note"}} {
		t.Setenv("ANTIGRAVITY_CONVERSATION_ID", fmt.Sprintf("00000000-0000-4000-8000-00000000000%d", i))
		// Reach report validation without ever opening a terminal.
		t.Setenv("OSC7577_TOKEN", "invalid")
		var out, warnings bytes.Buffer
		app := f.app(a, &out)
		app.Err = &warnings
		if err := app.Run(args...); err != nil {
			t.Fatal(err)
		}
		contains(t, warnings.String(), "Rex resume:")
		if _, ok := os.LookupEnv("OSC7577_TOKEN"); ok {
			t.Fatal("report token retained")
		}
	}
}

func TestResumeCommand(t *testing.T) {
	const codex = "00000000-0000-4000-8000-000000000001"
	const agyID = "00000000-0000-4000-8000-000000000003"
	t.Setenv("CODEX_THREAD_ID", codex)
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", agyID)
	t.Setenv("ANTIGRAVITY_ROOT_CONVERSATION_ID", agyID)
	t.Setenv("ANTIGRAVITY_PARENT_CONVERSATION_ID", "")
	for provider, want := range map[string][3]string{
		"codex":       {},
		"antigravity": {"agy", "--conversation", agyID},
		"claude":      {},
	} {
		agent := Agent{Program: provider}
		agent.startFlags([]string{provider, "-i", "explain --model other", "--model", "mini"})
		if got := agent.resumeCommand(); got != want {
			t.Fatal(provider, got)
		}
	}
	agy := Agent{Program: "antigravity"}
	t.Setenv("ANTIGRAVITY_ROOT_CONVERSATION_ID", "another")
	if agy.resumeCommand()[2] != "" {
		t.Fatal("reported a child conversation")
	}
	t.Setenv("ANTIGRAVITY_ROOT_CONVERSATION_ID", "")
	t.Setenv("ANTIGRAVITY_PARENT_CONVERSATION_ID", agyID)
	if agy.resumeCommand()[2] != "" {
		t.Fatal("ignored parent conversation")
	}
}

func TestProcessArgs(t *testing.T) {
	if got := processArgs(os.Getpid()); !slices.Equal(got, os.Args) {
		t.Fatalf("kernel returned %d arguments, expected exactly the process's %d arguments", len(got), len(os.Args))
	}
}

func TestStartFlags(t *testing.T) {
	for _, c := range []struct {
		args []string
		name string
	}{
		{[]string{"claude", "--model", "fable", "--effort", "high", "-p", "explain --effort max please"}, "fable-high"},
		{[]string{"codex", "-c", `model_reasoning_effort="xhigh"`}, "codex-mini-xhigh"},
		{[]string{"grok", "--model=ace", "--reasoning-effort=low"}, "grok-ace-low"},
		{[]string{"claude", "-p", "explain --effort max today"}, "claude-mini-low"},
		{[]string{"codex", "--", "--model", "wrong"}, "codex-mini-low"},
		{[]string{"claude", "-c", "--effort", "high"}, "claude-mini-high"},
	} {
		agent := Agent{Program: c.args[0], Model: "mini", Effort: "low"}
		agent.startFlags(c.args)
		if got := automatic(agent); got != c.name {
			t.Errorf("%q: got %q, want %q", c.args, got, c.name)
		}
	}
}

func TestAntigravityModelEffort(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"agy", "--model", "gemini-4-carbon-high"}, "agy-carbon-high"},
		{[]string{"agy", "--model=Gemini Carbon (High)"}, "agy-carbon-high"},
		{[]string{"agy", "--effort=low", "-m", "Gemini Neon (XHigh)"}, "agy-neon-low"},
		{[]string{"agy", "--model", "gemini-4-neon-high", "--effort", "max"}, "agy-neon-max"},
		{[]string{"agy", "--model", "gemini-4-neon-pro"}, "neon-pro-medium"},
	} {
		agent := Agent{Program: "antigravity", Effort: "medium"}
		agent.startFlags(tt.args)
		if got := automatic(agent); got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.args, got, tt.want)
		}
	}
}

func TestRejectNestedAgents(t *testing.T) {
	if os.Getenv("AGENTCHUTE_TEST_CHILD") == "1" {
		io.Copy(io.Discard, os.Stdin)
		return
	}
	dir := filepath.Join(t.TempDir(), "My Tools")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, argv0, script string
		allowed             bool
	}{
		{"claude", "claude", "harmless.js", false},
		{"claude", "node", "harmless.js", false},
		{"node", "node", "codex.js", false},
		{"sh", "sh", "codex.js", true},
	} {
		path := filepath.Join(dir, test.name)
		// Each copy is written once: Linux refuses to open a program for writing while it
		// runs, and for a moment after it ended.
		if _, err := os.Lstat(path); err != nil {
			if err := os.WriteFile(path, binary, 0700); err != nil {
				t.Fatal(err)
			}
		}
		script := filepath.Join(dir, test.script)
		cmd := exec.Command(path, "-test.run=^TestRejectNestedAgents$", script)
		cmd.Args[0] = test.argv0
		cmd.Env = append(os.Environ(), "AGENTCHUTE_TEST_CHILD=1")
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		err = verifyCaller(cmd.Process.Pid, os.Getpid())
		input.Close()
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		if (err == nil) != test.allowed {
			t.Errorf("%+v: %v", test, err)
		}
	}
}

func TestNestedAgentScript(t *testing.T) {
	for _, args := range [][]string{
		{"node", "--require", "init.js", "/My Programs/codex.js"},
		{"node", "--require", "/My Programs/codex.js", "harmless.js"},
		{"node", "-r", "/My Programs/codex.js", "harmless.js"},
		{"node", "--require=/My Programs/codex.js", "harmless.js"},
		{"node", "--require", "codex.js"},
		{"node", "--import", "/bin/@anthropic-ai/claude-code/cli.js", "tool.js"},
		{"node", "--experimental-loader", "codex.js", "app.js"},
		{"bun", "--preload", "init.js", "/My Programs/codex.js"},
		{"bun", "--preload=codex.js", "main.ts"},
		{"node", "--import", "module.mjs", "/My Programs/@anthropic-ai/claude-code/cli.js"},
	} {
		if !nestedAgent("/bin/"+args[0], args) {
			t.Errorf("missed nested agent in %q", args)
		}
	}
	for _, args := range [][]string{
		{"node", "test.js", "codex.js"}, {"node", "helper.cjs", "codex"},
		{"node", "/usr/local/bin/tsx", "run.ts", "claude"}, {"node"},
		{"node", "--require", "init.js", "tool", "--import", "codex.js"},
	} {
		if nestedAgent("/bin/node", args) {
			t.Errorf("ordinary tool mistaken for an agent in %q", args)
		}
	}
}

func TestRuntimeEntryPoints(t *testing.T) {
	for _, args := range [][]string{
		{"node", "--env-file", "/dev/null", "/My Programs/codex.js"},
		{"node", "--env-file=/dev/null", "/My Programs/codex.js"},
		{"node", "--cpu-prof-dir", "/tmp", "--require", "/My Programs/codex.js", "harmless.js"},
		{"node", "--cpu-prof-dir=/tmp", "--require", "codex.js", "harmless.js"},
		{"node", "codex.mjs"}, {"node", "codex.cjs"}, {"node", "claude.mjs"},
		{"node", "--require=claude.cjs", "helper.cjs"},
		{"node", "--", "/My Programs/codex.js"},
		{"deno", "run", "--allow-all", "codex.js"},
		{"deno", "run", "npm:@anthropic-ai/claude-code"},
		{"deno", "run", "npm:@anthropic-ai/claude-code@2.1.0"},
	} {
		if !nestedAgent("/bin/"+args[0], args) {
			t.Errorf("missed nested agent in %q", args)
		}
	}
	for _, args := range [][]string{
		{"node", "--env-file", "codex.js", "helper.cjs", "claude"},
		{"node", "--cpu-prof-dir", "/tmp/claude", "helper.cjs", "codex"},
		{"node", "helper.cjs", "--import", "claude.mjs"},
		{"node", "/My Programs/codex/helper.js"}, {"node", "/opt/claude/tool.js"},
		{"node", "helper.cjs", "--", "codex.mjs"}, {"node", "-"},
		{"node", "-e", "/My Programs/codex.js"},
		{"deno", "run", "npm:@anthropic-ai/claude-code-helper"},
		{"npx", "--yes", "@anthropic-ai/claude-code"},
		{"sh", "stay.sh"}, {"sh", "claude"},
	} {
		if nestedAgent("/bin/"+args[0], args) {
			t.Errorf("ordinary tool mistaken for an agent in %q", args)
		}
	}
}
