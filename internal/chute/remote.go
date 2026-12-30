package chute

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const remoteHelp = `usage: agentchute-rex remote [HOST PANE [--program FILE]]
       agentchute-rex remote HOST DIR --remove

Run in the team folder at home. Without arguments, list connected folders.
1. Find the session with rex -S HOST ls. Get the full ID (block:...) with
   rex -S HOST block ls -s SESSION --short=false
2. Confirm DIR exists first. A missing folder makes rex run -c use $HOME.
   Start with rex -S HOST run -s SESSION -c 'DIR' -- AGENT FLAGS
   With no session use rex -S HOST new NAME -c 'DIR' -- AGENT FLAGS
   Then look up the new block ID with rex -S HOST block ls -s NAME --short=false
   Use your unattended settings. Add --interactive before -- if PATH needs
   .zshrc. Use the intended folder directly, without worktree options.
3. Invite the block ID with agentchute-rex remote HOST PANE. This installs the
   program if needed and updates AGENTS.md in the agent's launch folder.
   For a different OS or architecture, run the printed go build command in
   a copy of the agentchute-rex repo. Repeat the invitation with --program FILE.
4. Run agentchute-rex remote from the shell to check the link.
   Run agentchute-rex who inside a joined agent to check membership.
   A new folder may require approval on the host. If the agent does not join,
   inspect rex -S HOST capture -b PANE.
Removal leaves the host's instructions and program in place.`

func containsFolder(parent, dir string) bool {
	// Keep unavailable paths reserved. Existing folders can have aliases
	// through symlinks or a case-insensitive filesystem.
	if strings.HasPrefix(dir+"/", parent+"/") {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	for {
		if sameFolder(parent, dir) {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

func disjoint(dir string, others []string) error {
	for _, other := range others {
		if containsFolder(dir, other) || containsFolder(other, dir) {
			return fmt.Errorf("team folders overlap: %q and %q", dir, other)
		}
	}
	return nil
}

const unsafeLaunch = "refusing / or the host home folder. Confirm DIR exists, as rex run -c falls back to $HOME for a missing folder"

// Runs on the host. Register no local team, mailbox, wake script or reopen rules.
func (a App) hostSetup(args []string) error {
	if len(args) != 3 || args[0] == "" || !filepath.IsAbs(args[2]) {
		return errors.New("invalid host setup")
	}
	home, op, dir := args[0], args[1], args[2]
	socket := filepath.Join(a.Home, "home.sock")
	if !filepath.IsAbs(socket) || len(socket) > 103 {
		return fmt.Errorf("need an absolute socket path under 104 bytes: %q", socket)
	}
	return locked(a.Home, func() error {
		path := filepath.Join(a.Home, "away.json")
		var away awayList
		if err := load(path, &away); err != nil && !os.IsNotExist(err) {
			return err
		}
		if away.Home != "" && away.Home != home {
			return fmt.Errorf("this host is already connected to another home. If that pairing is obsolete, delete %q on the host and retry", path)
		}
		if op == "remove" {
			away.Dirs = slices.DeleteFunc(away.Dirs, func(s string) bool { return s == dir })
			if len(away.Dirs) == 0 {
				away.Home = ""
			}
			return save(path, away)
		}
		if op != "add" {
			return errors.New("invalid host setup")
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		if resolved != dir {
			return fmt.Errorf("remote folder changed: %q", dir)
		}
		account, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if dir == "/" || sameFolder(dir, account) {
			return errors.New(unsafeLaunch)
		}
		if !slices.Contains(away.Dirs, dir) {
			if err := disjoint(dir, away.Dirs); err != nil {
				return err
			}
		}
		s := store{home: a.Home}
		if err := s.loadTeams(false); err != nil {
			return err
		}
		if err := disjoint(dir, s.teams); err != nil {
			return err
		}
		action, err := a.writeBlock(dir)
		if err != nil {
			return err
		}
		claude := filepath.Join(dir, "CLAUDE.md")
		if fi, err := os.Lstat(claude); os.IsNotExist(err) {
			if err := replace(claude, []byte("@AGENTS.md\n"), 0644); err != nil {
				return err
			}
		} else if err != nil || !fi.Mode().IsRegular() {
			fmt.Fprintln(a.Err, "Warning: check @AGENTS.md in", claude)
		} else if text, err := os.ReadFile(claude); err != nil || !slices.Contains(strings.Fields(string(text)), "@AGENTS.md") {
			fmt.Fprintln(a.Err, "Warning: add @AGENTS.md to", claude)
		}
		away.Home = home
		if !slices.Contains(away.Dirs, dir) {
			away.Dirs = append(away.Dirs, dir)
		}
		if err := save(path, away); err != nil {
			return err
		}
		_, err = fmt.Fprintf(a.Out, "%s\n%s\n", action, socket)
		return err
	})
}

// Reuse one private result file per setup, with a separate name for any
// competing home.
type hostTask struct {
	Client
	session, name string
}

func (c Client) task(session string) hostTask {
	return hostTask{c, session, ".agentchute-" + rand.Text()}
}

// Rex keeps a failed command's pane. The outer shell always exits successfully,
// even if home stops waiting. Only the inner shell runs the task itself.
func (t hostTask) block(script string, args ...string) error {
	argv := []string{"run", "-s", t.session, "--focus=false", "--wait", "--", "/bin/sh", "-c",
		"set +e\n" + script + "\nexit 0", "agentchute-rex", t.name}
	return t.run(nil, append(argv, args...)...)
}

func (t hostTask) cleanup() {
	t.block(`rm -f "$HOME/$1"`)
}

// Open the result before starting work so cleanup can unlink it on timeout.
// A fresh tag distinguishes the exit status from output or an earlier result.
func (t hostTask) output(script string, args ...string) (string, error) {
	dir, err := os.MkdirTemp("", "chute-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "result")
	const capture = `umask 077
file=$HOME/$1
tag=$2
shift 2
(
  /bin/sh -c "$@"
  printf '\n%s %s' "$tag" "$?"
) >"$file" 2>&1`
	tag := rand.Text()
	if err := t.block(capture, append([]string{tag, script, "setup"}, args...)...); err != nil {
		return "", err
	}
	if err := t.run(nil, "cp", ":"+t.name, path); err != nil {
		return "", fmt.Errorf("cannot read host command result (Rex fs block required): %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	out, status, ok := strings.Cut(string(data), "\n"+tag+" ")
	if !ok {
		return "", errors.New("missing or stale host command result")
	}
	if status != "0" {
		return "", fmt.Errorf("host command: exit status %s: %s", status, strings.TrimSpace(out))
	}
	return strings.TrimSuffix(out, "\n"), nil
}

const probe = `set -e
cd -P "$1"
if [ "$PWD" = / ] || [ "$PWD" -ef "$HOME" ]; then echo '` + unsafeLaunch + `'; exit 1; fi
pwd -P
uname -s
uname -m
mkdir -p "$HOME/.local/bin"
if test -x "$HOME/.local/bin/agentchute-rex"; then
 (shasum -a 256 "$HOME/.local/bin/agentchute-rex" 2>/dev/null || sha256sum "$HOME/.local/bin/agentchute-rex" 2>/dev/null || echo unknown) | cut -d' ' -f1
else echo missing; fi
found=$(command -v agentchute-rex || true)
case "$found" in
 "$HOME/.local/bin/agentchute-rex") echo ok;;
 "") case ":$PATH:" in *:"$HOME/.local/bin":*) echo ok;; *) echo path;; esac;;
 *) echo shadowed;;
esac`

func (a App) install(job hostTask, dir, team, file string, h *host) error {
	info, err := job.output(probe, dir)
	if err != nil {
		return err
	}
	fields := strings.Split(info, "\n")
	if len(fields) != 5 || !filepath.IsAbs(fields[0]) {
		return fmt.Errorf("invalid host probe: %q", info)
	}
	dir = fields[0]
	if owner := h.Dirs[dir]; owner != "" && owner != team {
		return fmt.Errorf("folder already belongs to %q", owner)
	}
	system, arch := strings.ToLower(fields[1]), fields[2]
	switch arch {
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	}
	if file == "" {
		if system != runtime.GOOS || arch != runtime.GOARCH {
			return fmt.Errorf("run this in a copy of the agentchute-rex repo, then repeat the invitation with --program FILE\nGOOS=%s GOARCH=%s go build -o FILE .", system, arch)
		}
		file, err = os.Executable()
		if err != nil {
			return err
		}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if fields[4] != "ok" {
		fmt.Fprintln(a.Err, `Put $HOME/.local/bin first on PATH in ~/.zprofile or ~/.profile on the host and restart the agent if necessary.`)
	}
	// An unchanged binary does not guarantee the host still has its
	// instructions or pairing. Repeat setup on every explicit invitation.
	setup := `exec "$HOME/.local/bin/agentchute-rex" host-setup "$@"`
	if hash != fields[3] {
		// Rex publishes the copy atomically and preserves its mode.
		if err := job.run(nil, "cp", file, ":.local/bin/agentchute-rex"); err != nil {
			return err
		}
		if fileInfo, err := os.Stat(file); err != nil || fileInfo.Mode().Perm()&0122 != 0100 {
			setup = `chmod 700 "$HOME/.local/bin/agentchute-rex" && ` + setup
		}
		fmt.Fprintln(a.Out, "Installed agentchute-rex on", job.Server)
	}
	result, err := job.output(setup, h.Home, "add", dir)
	if err != nil {
		return err
	}
	lines := strings.Split(result, "\n")
	socket := lines[len(lines)-1]
	if !filepath.IsAbs(socket) || len(socket) > 103 || h.Socket != "" && h.Socket != socket {
		return fmt.Errorf("invalid or changed host socket %q", socket)
	}
	action := "Updated" // Older hosts always rewrote the block and printed only the socket.
	for _, line := range lines[:len(lines)-1] {
		if line == "Checked" || line == "Updated" {
			action = line
		} else {
			fmt.Fprintln(a.Err, line)
		}
	}
	h.Socket, h.Build = socket, hash
	h.Dirs[dir] = team
	fmt.Fprintln(a.Out, action, "AGENTS.md in", dir, "on", job.Server)
	return nil
}

func (a App) remote(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(a.Out, remoteHelp)
		return err
	}
	if len(args) == 0 {
		for _, name := range slices.Sorted(maps.Keys(a.hosts)) {
			h := a.hosts[name]
			state := "down"
			if running(h.dir(a.Home)) {
				state = "running"
				if _, err := linkProgram(h.dir(a.Home)); err != nil {
					state = "needs repair"
				}
			}
			for _, d := range slices.Sorted(maps.Keys(h.Dirs)) {
				fmt.Fprintf(a.Out, "%s %q -> %q  link %s\n", name, d, h.Dirs[d], state)
			}
			a.reportLink(name, a.Out)
		}
		return nil
	}
	remove := len(args) == 3 && args[2] == "--remove"
	if !remove && !(len(args) == 2 || len(args) == 4 && args[2] == "--program") {
		return errors.New(remoteHelp)
	}
	name, pane := args[0], args[1]
	if name == "" || strings.ContainsAny(name, " \t\n") {
		return errors.New(remoteHelp)
	}
	if !remove && !paneID.MatchString(pane) {
		return errors.New("short or invalid pane ID. Get the full ID (block:...) with rex -S HOST block ls -s SESSION --short=false")
	}
	var file string
	if len(args) == 4 {
		file = args[3]
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	s := store{home: a.Home}
	if err := s.loadTeams(false); err != nil {
		return err
	}
	team := s.enrolled(dir)
	if team == "" {
		return errors.New("run remote in a team folder at home")
	}
	if err := checkTeam(filepath.Join(team, folder)); err != nil && !(remove && os.IsNotExist(err)) {
		return err
	}
	// Serialize configuration changes only. No Rex call holds store.lock.
	lock, err := lockFile(a.Home, "remote.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	a.hosts, err = readHosts(a.Home)
	if err != nil {
		return err
	}
	h := a.hosts[name]
	c := Client{Server: name, Remote: true}
	if remove {
		dir := filepath.Clean(pane)
		if h.Dirs[dir] != team {
			return errors.New("no such remote folder for this team")
		}
		return a.disconnect(c, h, dir)
	}
	var p pointer
	if err := load(filepath.Join(a.Home, "panes", pane), &p); err != nil && !os.IsNotExist(err) {
		return err
	}
	if p.Left && p.Host == name {
		return errors.New("this pane left the team. Its agent must run agentchute-rex join <name> to return, only when a person asks")
	}
	h.ID, err = c.identity(h.ID)
	if err != nil {
		return err
	}
	for other, known := range a.hosts {
		if h.ID == known.ID && other != name {
			return fmt.Errorf("this host is already configured as %s", other)
		}
	}
	sid, err := c.session()
	if err != nil {
		return err
	}
	front, err := c.Caller(pane, true)
	if err != nil {
		return err
	}
	root := h.dir(a.Home)
	if len(filepath.Join(root, "in")) > 103 {
		return errors.New("home socket path exceeds 103 bytes")
	}
	if err := privateDir(root); err != nil {
		return err
	}
	if h.Home == "" {
		// A failed setup or offline removal may leave this ID on the host.
		// Keep it across retries even when hosts.json has no entry.
		id := filepath.Join(root, "home.json")
		if err := load(id, &h.Home); os.IsNotExist(err) {
			h.Home = rand.Text()
			if err := save(id, h.Home); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		h.Dirs = map[string]string{}
	}
	// Re-inviting after a chdir must not write to a different project.
	if p.active() && p.Host == name {
		current := member{Address: Address{pane, p.Team}}
		if load(current.memberPath(), &current) == nil && current.inFront(front) {
			front.Dir = current.Launch
		}
	}
	if err := a.connect(c, sid, front.Dir, team, file, &h); err != nil {
		return err
	}
	lock.Close()
	return a.invite(name, h, pane, team, front)
}

func (a App) connect(c Client, sid, dir, team, file string, h *host) error {
	job := c.task(sid)
	defer job.cleanup()
	if err := a.install(job, dir, team, file, h); err != nil {
		return err
	}
	a.hosts[c.Server] = *h
	if err := locked(a.Home, a.saveHosts); err != nil {
		return err
	}
	a.startLinks(false)

	// The first forward can take longer than a single Rex call.
	deadline := time.Now().Add(15 * time.Second)
	for {
		_, err := job.output(`exec "$HOME/.local/bin/agentchute-rex" ping`)
		if err == nil {
			return nil
		}
		if time.Until(deadline) <= time.Second {
			a.reportLink(c.Server, a.Err)
			return fmt.Errorf("host could not reach this home: %w\nIf ~/.agentchute-rex was deleted on the host, run agentchute-rex remote HOST DIR --remove at home, then invite the pane again", err)
		}
		time.Sleep(time.Second)
	}
}

func (a App) saveHosts() error { return save(filepath.Join(a.Home, "hosts.json"), a.hosts) }

func (a App) invite(name string, h host, pane, team string, front Agent) error {
	memberName := func() string {
		m := member{Address: Address{pane, team}}
		var p pointer
		if load(filepath.Join(a.Home, "panes", pane), &p) == nil && p.active() && p.Team == team && p.Host == name && load(m.memberPath(), &m) == nil && m.Host == name && m.inFront(front) {
			return m.Name
		}
		return ""
	}
	if memberName() == "" {
		if err := a.Invite(h.dir(a.Home), name, h.ID, pane, front.Program, front.PID); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if joined := memberName(); joined != "" {
			_, err := fmt.Fprintln(a.Out, pane, "joined as", joined)
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("no join within a minute, inspect rex -S %s capture -b %s", name, pane)
}

func (a App) disconnect(c Client, h host, dir string) error {
	// Forget the binding at home even if the machine was lost or its label
	// now resolves elsewhere. Never run housekeeping on a replacement.
	_, hostErr := c.identity(h.ID)
	if hostErr == nil {
		var sid string
		sid, hostErr = c.session()
		if hostErr == nil {
			job := c.task(sid)
			_, hostErr = job.output(`exec "$HOME/.local/bin/agentchute-rex" host-setup "$@"`, h.Home, "remove", dir)
			job.cleanup()
		}
	}
	delete(h.Dirs, dir)
	if len(h.Dirs) == 0 {
		delete(a.hosts, c.Server)
	}
	if err := locked(a.Home, func() error {
		s := store{home: a.Home, warn: a.Err, now: time.Now()}
		if err := s.load(false); err != nil {
			return err
		}
		for _, m := range s.members {
			if m.Host == c.Server && m.Launch == dir {
				if err := s.remove(m, pointer{}); err != nil {
					return err
				}
			}
		}
		return a.saveHosts()
	}); err != nil {
		return err
	}
	if len(h.Dirs) == 0 {
		d := h.dir(a.Home)
		if err := replace(filepath.Join(d, "wake.token"), []byte("removed"), 0600); err != nil && !os.IsNotExist(err) {
			return err
		}
		deadline := time.Now().Add(8 * time.Second)
		for running(d) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if hostErr == nil {
			if _, hostErr = c.identity(h.ID); hostErr == nil {
				var f forward
				f, hostErr = c.forward(h, filepath.Join(d, "in"))
				if hostErr == nil && f.Block != "" {
					hostErr = c.run(nil, "forward", "close", "-s", f.Session, f.Block)
				}
			}
		}
	}
	if hostErr != nil {
		_, err := fmt.Fprintf(a.Err, "Disconnected at home only. The original host may still have the away.json entry and Rex forward (%v). Its program, AGENTS.md and CLAUDE.md remain.\n", hostErr)
		return err
	}
	_, err := io.WriteString(a.Out, "Disconnected. AGENTS.md, CLAUDE.md and the program remain on the host.\n")
	return err
}
