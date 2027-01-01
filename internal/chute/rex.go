package chute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// A missing pane is meaningful only in a complete, successful server snapshot.
type Rex interface {
	Windows() (map[string]string, error)
	Caller(pane string, adopt bool) (Agent, error)
	Rename(pane, name string) error
	State(pane string) (string, error)
}

type Agent struct {
	Program, Dir, Cwd, Model, Effort string
	PID                              int
	Started, GrokHome                string
}

type Client struct {
	Server string
	Remote bool
}

func (c Client) run(dst any, args ...string) error {
	limit := 5 * time.Second
	// Only uploading the program needs a longer timeout. A ping reads
	// back a small result file and must not wait a minute for it.
	if args[0] == "cp" && strings.HasPrefix(args[2], ":") {
		limit = time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	opts := []string{"--autostart=false"}
	if c.Server != "" {
		opts = append(opts, "-S", c.Server)
	}
	data, err := exec.CommandContext(ctx, "rex", append(opts, args...)...).Output()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("rex %s: %w", args[0], ctx.Err())
		}
		if e, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("rex %s: %w: %s", args[0], err, strings.TrimSpace(string(e.Stderr)))
		}
		return err
	}
	if dst == nil {
		return nil
	}
	return json.Unmarshal(data, dst)
}

func (c Client) Windows() (map[string]string, error) {
	var list struct {
		Sessions []struct {
			ID string `json:"session_id"`
		}
	}
	if err := c.run(&list, "ls", "--json"); err != nil {
		return nil, err
	}
	windows := make(map[string]string)
	placed := false
	for _, s := range list.Sessions {
		if s.ID == "" {
			return nil, fmt.Errorf("Rex returned a session without an ID")
		}
		var view struct {
			Blocks []struct {
				ID     string `json:"block_id"`
				Window string `json:"window_id"`
			}
		}
		if err := c.run(&view, "block", "ls", "-s", s.ID, "--json"); err != nil {
			return nil, err
		}
		if view.Blocks == nil {
			return nil, fmt.Errorf("Rex returned no block list for %s", s.ID)
		}
		for _, p := range view.Blocks {
			if !paneID.MatchString(p.ID) {
				return nil, fmt.Errorf("invalid Rex block in %s", s.ID)
			}
			windows[p.ID] = p.Window
			placed = placed || p.Window != ""
		}
	}
	// A detached tunnel alone is not proof that restoration is complete.
	if c.Remote && !placed {
		return nil, nil
	}
	return windows, nil
}

func (c Client) Rename(pane, name string) error {
	return c.run(nil, "block", "rename", "-s", pane, pane, name)
}

// A Claude Code whose turn has ended while commands it started still run in the background
// keeps a "working" record for each of them, and its input box is at rest. Its own record
// then says "done" or "idle", or "working" with a text like "1 shell still running" or
// "1 shell, 1 monitor still running". In a turn the text is the step it is on. wake.lua
// has the same rule.
var waitsText = regexp.MustCompile(`^[0-9]+ (shells?|monitors?)(, [0-9]+ (shells?|monitors?))* still running$`)

func (c Client) State(pane string) (string, error) {
	var result struct {
		Records []struct {
			ID, State, App, Msg string
			Owner               struct{ PID int }
		}
	}
	if err := c.run(&result, "block", "call", "-s", pane, "-b", pane, "program_status"); err != nil {
		return "", err
	}
	// Only when no other program in the pane reports anything, as in wake.lua.
	own, helpers, waits := 0, 0, false
	var app string
	var owner int
	for _, r := range result.Records {
		switch {
		case r.ID != "":
			if r.State == "working" {
				helpers++
			}
		default:
			own++
			app, owner = r.App, r.Owner.PID
			waits = r.App == "claude-code" && (r.State == "idle" || r.State == "done" ||
				(r.State == "working" && waitsText.MatchString(r.Msg)))
		}
	}
	parked := own == 1 && helpers > 0 && waits
	state := "unknown"
	for _, r := range result.Records {
		switch r.State {
		case "blocked":
			return "blocked", nil
		case "error":
			state = "error"
		case "working":
			if parked {
				if r.ID == "" && state == "unknown" {
					state = "done"
				}
			} else if state != "error" {
				state = "working"
			}
		case "idle", "done":
			if r.ID == "" && state == "unknown" {
				state = r.State
			}
		}
	}
	if state == "idle" || state == "done" {
		switch app {
		case "claude-code", "codex", "grok", "antigravity":
		default:
			return "unknown", nil
		}
		front, err := c.Caller(pane, true)
		if err != nil || owner <= 1 || front.PID != owner {
			return "unknown", nil
		}
	}
	return state, nil
}

type process struct {
	PID                            int
	Name, Cwd, Argv0, Script, Path string
	InvokedPath                    string `json:"invoked_path"`
}

func program(path string) string {
	name := filepath.Base(path)
	switch ext := filepath.Ext(name); ext {
	case ".js", ".mjs", ".cjs":
		name = strings.TrimSuffix(name, ext)
	}
	switch name {
	case "codex", "claude", "grok":
		return name
	case "agy", "antigravity":
		return "antigravity"
	}
	return ""
}

func (p process) provider() string {
	for _, s := range []string{p.Name, p.InvokedPath, p.Argv0, p.Script, p.Path} {
		if name := program(s); name != "" {
			return name
		}
	}
	return ""
}

// An explicit effort wins over the model's effort in either flag order.
func (a *Agent) startFlags(args []string) {
	explicitEffort := false
	for i := 1; i < len(args); i++ {
		key, val, inline := strings.Cut(args[i], "=")
		switch key {
		case "--":
			return
		case "-c", "--config":
			if a.Program != "codex" {
				continue
			}
		case "-m", "--model", "--effort", "--reasoning-effort":
		default:
			continue
		}
		if !inline {
			i++
			if i == len(args) {
				return
			}
			val = args[i]
		}
		if key == "-c" || key == "--config" {
			key, val, _ = strings.Cut(val, "=")
			val = strings.Trim(val, "\"'")
		}
		switch key {
		case "--model", "-m", "model":
			if a.Program == "antigravity" {
				var effort string
				val, effort = antigravityModel(val)
				if !explicitEffort && effort != "" {
					a.Effort = effort
				}
			}
			a.Model = val
		case "--effort", "--reasoning-effort", "model_reasoning_effort":
			explicitEffort = true
			a.Effort = val
		}
	}
}

var errNoAgent = errors.New("no foreground agent")

func (c Client) paneProcess(pane string) (process, []process, error) {
	var result struct {
		Foreground process
		Ancestors  []process
	}
	if err := c.run(&result, "block", "call", "-s", pane, "-b", pane, "process"); err != nil {
		if strings.Contains(err.Error(), "target not found") || strings.Contains(err.Error(), "no open block has ID") {
			return process{}, nil, fmt.Errorf("pane not found: %s", pane)
		}
		return process{}, nil, err
	}
	return result.Foreground, result.Ancestors, nil
}

func (c Client) Caller(pane string, adopt bool) (Agent, error) {
	fg, ancestors, err := c.paneProcess(pane)
	if err != nil {
		return Agent{}, err
	}
	agent := Agent{Program: fg.provider(), Dir: fg.Cwd, Cwd: fg.Cwd, PID: fg.PID}
	if agent.Program == "" || fg.PID <= 1 {
		return Agent{}, fmt.Errorf("%w in %s", errNoAgent, pane)
	}
	for _, p := range ancestors {
		switch strings.TrimPrefix(filepath.Base(p.Name), "-") {
		case "sh", "zsh", "bash", "fish", "dash", "ksh", "nu":
			agent.Dir = p.Cwd
			goto shellFound
		}
	}
shellFound:
	if c.Remote {
		return agent, nil
	}
	// Rex preserves pane IDs over reboots. A PID on its own can be reused.
	start := exec.Command("/bin/ps", "-p", strconv.Itoa(fg.PID), "-o", "lstart=")
	start.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	data, err := start.Output()
	if err != nil || strings.TrimSpace(string(data)) == "" {
		return Agent{}, fmt.Errorf("cannot verify process start in %s", pane)
	}
	agent.Started = strings.TrimSpace(string(data))
	if agent.Program == "grok" {
		agent.GrokHome = readProcess(fg.PID, true).grokHome
	}
	if adopt {
		// The wake script runs outside the pane and checks the status owner itself.
		return agent, nil
	}
	if err := verifyCaller(os.Getppid(), fg.PID); err != nil {
		return Agent{}, err
	}
	return agent, nil
}

// Grok gives child commands their own session ID without a parent marker in
// the environment. Only an identifiable main session may replace the report.
func (a Agent) mainGrokSession(id string) bool {
	if !sessionID.MatchString(id) || !filepath.IsAbs(a.Dir) {
		return false
	}
	root := os.Getenv("GROK_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		root = filepath.Join(home, ".grok")
	}
	group := strings.ReplaceAll(url.QueryEscape(a.Dir), "+", "%20")
	var summary struct {
		Info struct {
			ID, Cwd string
		}
		Kind json.RawMessage `json:"session_kind"`
	}
	path := filepath.Join(root, "sessions", group, id, "summary.json")
	return load(path, &summary) == nil && summary.Info.ID == id && summary.Info.Cwd == a.Dir && summary.Kind == nil
}

// Rex applies its own trust rule to the owner's original argv. Never copy flags
// or prompts into the report.
func (a Agent) resumeCommand() [3]string {
	switch a.Program {
	case "grok":
		if id := os.Getenv("GROK_SESSION_ID"); a.mainGrokSession(id) {
			return [3]string{"grok", "--resume", id}
		}
	case "antigravity":
		id := os.Getenv("ANTIGRAVITY_CONVERSATION_ID")
		root := os.Getenv("ANTIGRAVITY_ROOT_CONVERSATION_ID")
		if (root == "" || root == id) && os.Getenv("ANTIGRAVITY_PARENT_CONVERSATION_ID") == "" {
			return [3]string{"agy", "--conversation", id}
		}
	}
	return [3]string{}
}

var sessionID = regexp.MustCompile("^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$")
var resumeToken = regexp.MustCompile("^[A-Za-z0-9_-]{22,64}$")

func (a Agent) reportResume(argv [3]string, token string) error {
	if a.PID <= 1 || !sessionID.MatchString(argv[2]) || !resumeToken.MatchString(token) {
		return fmt.Errorf("requires a foreground agent, a session UUID and a Rex resume token")
	}
	if !filepath.IsAbs(a.Dir) || !utf8.ValidString(a.Dir) || strings.IndexFunc(a.Dir, unicode.IsControl) >= 0 {
		return fmt.Errorf("invalid resume folder")
	}
	// A tool shell can have its own PTY. Write to the verified foreground
	// agent's terminal so the report reaches Rex instead of the tool output.
	name, err := exec.Command("/bin/ps", "-p", strconv.Itoa(a.PID), "-o", "tty=").Output()
	if err != nil {
		return err
	}
	path := filepath.Join("/dev", strings.TrimSpace(string(name)))
	tty, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOCTTY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer tty.Close()
	info, err := tty.Stat()
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeCharDevice == 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return fmt.Errorf("invalid resume terminal")
	}
	_, err = tty.WriteString(resumeFrame(a.PID, time.Now().Unix(), argv, a.Dir, token))
	return err
}

func resumeFrame(pid int, now int64, argv [3]string, team, token string) string {
	encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	body := fmt.Sprintf("pid=%d:time=%d:argv=%s,%s,%s:cwd=%s", pid, now,
		encode(argv[0]), encode(argv[1]), encode(argv[2]), encode(team))
	mac := sha256.Sum256([]byte(body + ":" + token))
	return fmt.Sprintf("\x1b]7577;%s:mac=%x\x1b\\", body, mac)
}

type launchInfo struct {
	executable string
	args       []string
	grokHome   string
}

// ps flattens arguments. Keep the kernel's argument boundaries.
func processArgs(pid int) []string { return readProcess(pid, false).args }

// Only the foreground Grok's own setting applies to its worktrees. Neither
// the wake process nor a sender in another pane needs the rest of its environment.
func findGrokHome(raw []byte) string {
	for len(raw) > 0 {
		entry, rest, _ := bytes.Cut(raw, []byte{0})
		if len(entry) == 0 {
			break
		}
		if value, ok := bytes.CutPrefix(entry, []byte("GROK_HOME=")); ok {
			return string(value)
		}
		raw = rest
	}
	return ""
}

// A nested agent inherits REX_BLOCK. Stop at it before reaching its parent's mailbox.
func verifyCaller(pid, foreground int) error {
	for pid > 1 {
		if pid == foreground {
			return nil
		}
		line, err := exec.Command("/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "ppid=,comm=").Output()
		parent, command, ok := strings.Cut(strings.TrimSpace(string(line)), " ")
		if err != nil || !ok {
			break
		}
		info := readProcess(pid, false)
		command = strings.TrimSpace(command)
		if nestedAgent(command, info.args) || (info.executable != command && nestedAgent(info.executable, info.args)) {
			break
		}
		next, err := strconv.Atoi(parent)
		if err != nil || next == pid {
			break
		}
		pid = next
	}
	return fmt.Errorf("mail commands must run under the pane's foreground agent")
}

func nestedAgent(command string, argv []string) bool {
	return agentCommand(command, argv, program)
}

func agentCommand(command string, argv []string, identify func(string) string) bool {
	if identify(command) != "" || (len(argv) != 0 && identify(argv[0]) != "") {
		return true
	}
	runtime := filepath.Base(command)
	switch runtime {
	case "node", "nodejs", "bun", "deno":
	default:
		return false
	}
	if len(argv) == 0 { // The kernel did not return an argument list.
		return true
	}
	isAgent := func(path string) bool {
		const pkg = "@anthropic-ai/claude-code"
		// Deno can run the package directly, with an optional npm version.
		if rest, ok := strings.CutPrefix(strings.TrimPrefix(path, "npm:"), pkg); ok {
			return rest == "" || strings.HasPrefix(rest, "@") || strings.HasPrefix(rest, "/")
		}
		return identify(path) != "" || strings.Contains(path, "/"+pkg+"/")
	}
	// Inspect modules that run before the entry point and the entry point
	// itself. Everything following it belongs to that script.
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		option, value, inline := strings.Cut(arg, "=")
		switch option {
		case "-r", "--require", "--import", "--loader", "--experimental-loader", "--preload":
			if !inline {
				i++
				if i == len(argv) {
					return false
				}
				value = argv[i]
			}
			if isAgent(value) {
				return true
			}
		case "--env-file", "--env-file-if-exists", "--conditions", "-C", "--title",
			"--cpu-prof-dir", "--cpu-prof-name", "--cpu-prof-interval",
			"--heap-prof-dir", "--heap-prof-name", "--heap-prof-interval",
			"--diagnostic-dir", "--redirect-warnings", "--trace-event-file-pattern":
			// A separate option value is neither a module nor the entry point.
			if !inline {
				i++
			}
		case "-e", "--eval", "-p", "--print", "-":
			return false
		case "--":
			return i+1 < len(argv) && isAgent(argv[i+1])
		default:
			if strings.HasPrefix(arg, "-") || (arg == "run" && (runtime == "bun" || runtime == "deno")) {
				continue
			}
			return isAgent(arg)
		}
	}
	return false
}
