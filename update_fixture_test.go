//go:build darwin || linux

package main

// A private machine for the tests of `update`: two builds of this program, a folder that
// answers in place of GitHub, and a stand-in for rex. Nothing here reaches the network, a Rex
// server, or a file outside the test's own folder.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AlexAvilov/agentchute-rex/internal/ptytest"
)

const (
	oldVersion = "v0.1.3"
	newVersion = "v0.1.4"
	github     = "https://github.com/"
	repository = "AlexAvilov/agentchute-rex"
	assets     = "https://release-assets.githubusercontent.com/"

	// In the texts of the old build, so that it writes files the new one has to refresh.
	olderLine   = "An older line of the test."
	olderRule   = "-- An older rule of the test."
	olderScript = "-- An older script of the test."

	// In testdata/update/transport.go.
	transportMark = "the test transport of agentchute-rex"
)

func TestMain(m *testing.M) {
	// The lab puts this test binary on its PATH under the name rex.
	if filepath.Base(os.Args[0]) == "rex" {
		standInRex(os.Args[1:])
		return
	}
	// Started in the background by a script, a test ignores Ctrl-C, and so would every program
	// below it. A signal that is caught here is an ordinary one again in those.
	if signal.Ignored(os.Interrupt) {
		signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	}
	code := m.Run()
	if buildDir != "" {
		os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

// The pair

// updatePair is one release after another. Both have the test transport. The old one also
// has older texts: one line more in the instructions, the rules and the wake script.
type updatePair struct {
	old, new string
	archive  []byte // the new program as release.yml packs it
}

var (
	buildDir  string
	builtPair = sync.OnceValues(func() (*updatePair, error) {
		var p updatePair
		var older = map[string]string{}
		for file, change := range map[string]func(string) string{
			"docs/agents-block.md": func(s string) string {
				return strings.Replace(s, "\n<!-- agentchute-rex end -->", "\n"+olderLine+"\n<!-- agentchute-rex end -->", 1)
			},
			"wake/codex-rule.lua": func(s string) string { return olderRule + "\n" + s },
			"wake/wake.lua":       func(s string) string { return s + olderScript + "\n" },
		} {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			if older[file] = change(string(data)); older[file] == string(data) {
				return nil, fmt.Errorf("%s has no place for the older text", file)
			}
		}
		var wg sync.WaitGroup
		var oldErr, newErr error
		wg.Go(func() { p.old, oldErr = buildUpdate(oldVersion, older) })
		wg.Go(func() { p.new, newErr = buildUpdate(newVersion, nil) })
		wg.Wait()
		if err := errors.Join(oldErr, newErr); err != nil {
			return nil, err
		}
		program, err := os.ReadFile(p.new)
		if err != nil {
			return nil, err
		}
		p.archive, err = pack(standardFiles(string(program)))
		return &p, err
	})
	buildLock sync.Mutex
)

// buildUpdatePair builds both programs once for all tests.
func buildUpdatePair(t *testing.T) *updatePair {
	t.Helper()
	p, err := builtPair()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// buildUpdate builds this program as release.yml does, with the test transport and with other
// text in the files named in replace, by their path in the repository. The repository itself
// stays as it is.
func buildUpdate(version string, replace map[string]string) (string, error) {
	transport, err := os.ReadFile("testdata/update/transport.go")
	if err != nil {
		return "", err
	}
	replace = maps.Clone(replace)
	if replace == nil {
		replace = map[string]string{}
	}
	replace["internal/release/source.go"] = string(transport)
	program, err := goBuild(version, replace)
	if err != nil {
		return "", err
	}
	// go build ignores an overlay whose paths it does not know, without a word.
	data, err := os.ReadFile(program)
	if err == nil && !bytes.Contains(data, []byte(transportMark)) {
		err = errors.New("the build does not contain the test transport")
	}
	return program, err
}

func goBuild(version string, replace map[string]string) (string, error) {
	buildLock.Lock()
	if buildDir == "" {
		dir, err := os.MkdirTemp("", "agentchute-rex-update-")
		if err == nil {
			dir, err = filepath.EvalSymlinks(dir)
		}
		if err != nil {
			buildLock.Unlock()
			return "", err
		}
		buildDir = dir
	}
	buildLock.Unlock()
	dir, err := os.MkdirTemp(buildDir, version+"-")
	if err != nil {
		return "", err
	}
	root, err := os.Getwd()
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return "", err
	}
	overlay := struct{ Replace map[string]string }{map[string]string{}}
	for file, text := range replace {
		if _, err := os.Stat(filepath.Join(root, file)); err != nil {
			return "", err
		}
		other := filepath.Join(dir, strings.ReplaceAll(file, "/", "-"))
		if err := os.WriteFile(other, []byte(text), 0o600); err != nil {
			return "", err
		}
		overlay.Replace[filepath.Join(root, file)] = other
	}
	data, err := json.Marshal(overlay)
	if err != nil {
		return "", err
	}
	list, program := filepath.Join(dir, "overlay.json"), filepath.Join(dir, "agentchute-rex")
	if err := os.WriteFile(list, data, 0o600); err != nil {
		return "", err
	}
	cmd := exec.Command("go", "build", "-overlay", list, "-trimpath", "-ldflags", "-s -w -X main.version="+version, "-o", program, ".")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build: %w\n%s", err, out)
	}
	return program, nil
}

// The release

// fixtureRelease is what the lab answers in place of GitHub.
type fixtureRelease struct {
	tag     string                   // the newest release
	moved   string                   // OWNER/REPO, when the repository has another place now
	files   []fixtureFile            // in the archive, nil for the files of a real release
	sums    string                   // checksums.txt, "" for the right one
	answers map[string]fixtureAnswer // by address, before the usual answers
}

type fixtureFile struct {
	name, body string
	kind       byte   // tar.TypeReg when 0
	link       string // for a link
}

// fixtureAnswer is one answer. Status 0 is a broken connection. File is a path in the folder
// github of the lab.
type fixtureAnswer struct {
	Status         int
	Location, File string
}

func standardFiles(program string) []fixtureFile {
	files := []fixtureFile{{name: "agentchute-rex", body: program}}
	for _, name := range []string{"LICENSE", "README.md"} {
		data, err := os.ReadFile(name)
		if err != nil {
			panic(err)
		}
		files = append(files, fixtureFile{name: name, body: string(data)})
	}
	return files
}

func pack(files []fixtureFile) ([]byte, error) {
	var out bytes.Buffer
	z, err := gzip.NewWriterLevel(&out, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	w := tar.NewWriter(z)
	for _, f := range files {
		if f.kind == 0 {
			f.kind = tar.TypeReg
		}
		if err := w.WriteHeader(&tar.Header{Name: f.name, Typeflag: f.kind, Linkname: f.link, Size: int64(len(f.body)), Mode: 0o755}); err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			return nil, err
		}
	}
	err = errors.Join(w.Close(), z.Close())
	return out.Bytes(), err
}

// The lab

// updateLab is one private machine with the old program installed.
type updateLab struct {
	t       *testing.T
	pair    *updatePair
	dir     string            // holds everything below
	home    string            // AGENTCHUTE_REX_HOME
	target  string            // the installed program
	rex     string            // the stand-in
	server  string            // REX_SERVER
	pane    string            // REX_BLOCK
	env     map[string]string // of every program started
	release fixtureRelease    // read again by each start, or by publish
	runs    []*updateRun
}

func (p *updatePair) lab(t *testing.T) *updateLab {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &updateLab{t: t, pair: p, dir: dir,
		home:   filepath.Join(dir, "user", ".agentchute-rex"),
		target: filepath.Join(dir, "bin", "agentchute-rex"),
		// As long as in the real Mac app: ps must not cut it.
		rex:     filepath.Join(dir, "Applications", "A Rex With A Name That Is Longer Than One Line Of A Terminal.app", "Contents", "MacOS", "rex"),
		server:  "unix://" + dir + "/rex.sock",
		pane:    "block:01a2c391-0000-7000-8000-000000000001",
		release: fixtureRelease{tag: newVersion},
	}
	l.env = map[string]string{
		"HOME": filepath.Join(dir, "user"), "USER": os.Getenv("USER"), "LANG": "C", "TERM": "xterm", "TMPDIR": dir,
		"PATH":                filepath.Dir(l.rex) + ":/usr/bin:/bin:/usr/sbin:/sbin",
		"AGENTCHUTE_REX_HOME": l.home, "REX_SERVER": l.server, "REX_BLOCK": l.pane,
	}
	for _, d := range []string{"user", "bin", "github", "points", "teams", filepath.Dir(l.rex)[len(dir)+1:]} {
		l.check(os.MkdirAll(filepath.Join(dir, d), 0o755))
	}
	l.write("lab", l.server+"\n"+l.pane) // the stand-in finds its lab by this file
	self, err := os.Executable()
	l.check(err)
	l.copy(self, l.rex)
	l.install(p.old)
	l.front("self")
	t.Cleanup(l.close)
	return l
}

func (l *updateLab) check(err error) {
	l.t.Helper()
	if err != nil {
		l.t.Fatal(err)
	}
}

func (l *updateLab) write(name, text string) {
	l.t.Helper()
	path := filepath.Join(l.dir, name)
	l.check(os.WriteFile(path+".new", []byte(text), 0o600))
	l.check(os.Rename(path+".new", path))
}

func (l *updateLab) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(l.dir, name))
	return string(data)
}

func (l *updateLab) copy(from, to string) {
	l.t.Helper()
	data, err := os.ReadFile(from)
	l.check(err)
	l.check(os.WriteFile(to+".new", data, 0o755))
	l.check(os.Rename(to+".new", to))
}

// install puts a program in the place of the installed one, as install.sh does.
func (l *updateLab) install(program string) { l.t.Helper(); l.copy(program, l.target) }

// close ends everything the lab has started and looks for calls no test expects.
func (l *updateLab) close() {
	l.write("stop", "")
	points, _ := filepath.Glob(filepath.Join(l.dir, "points", "*"))
	for _, p := range points {
		os.Remove(p)
	}
	for _, r := range l.runs {
		r.run.Close()
	}
	for quiet, tries := 0, 0; quiet < 5 && tries < 400; tries++ {
		if quiet++; held(filepath.Join(l.home, "wake.lock")) {
			quiet = 0
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, line := range append(l.requests(), l.rexCalls()...) {
		if strings.Contains(line, "UNEXPECTED") {
			l.t.Error(line)
		}
	}
	if l.t.Failed() {
		for i, r := range l.runs {
			l.t.Logf("run %d showed:\n%s", i+1, r.output())
		}
		l.t.Logf("requests: %q\nrex: %q\nwake: %q", l.requests(), l.rexCalls(), l.wakes())
	}
}

func held(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// file is the identity of the installed program now.
func (l *updateLab) file() os.FileInfo {
	l.t.Helper()
	info, err := os.Lstat(l.target)
	l.check(err)
	return info
}

// team makes a team folder with the installed program and returns its path.
func (l *updateLab) team(name string) string {
	l.t.Helper()
	dir := filepath.Join(l.dir, "teams", name)
	l.check(os.MkdirAll(dir, 0o755))
	cmd := l.command(l.target, "init")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		l.t.Fatalf("init in %s: %v\n%s", name, err, out)
	}
	return dir
}

// command is a program of the lab away from any terminal.
func (l *updateLab) command(program string, args ...string) *exec.Cmd {
	cmd := exec.Command(program, args...)
	cmd.Dir = l.env["HOME"]
	for name, value := range l.env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	return cmd
}

// reload starts the installed program as the config of Rex does, below a program named rex.
func (l *updateLab) reload() {
	l.t.Helper()
	if out, err := l.command(l.rex, "test-config", l.target, "wake").CombinedOutput(); err != nil {
		l.t.Fatalf("wake from the config: %v\n%s", err, out)
	}
}

// publish makes l.release what the next question gets.
func (l *updateLab) publish() {
	l.t.Helper()
	r := l.release
	archive, err := l.pair.archive, error(nil)
	if r.files != nil {
		archive, err = pack(r.files)
		l.check(err)
	}
	file := "agentchute-rex_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	if r.sums == "" {
		r.sums = fmt.Sprintf("%x  agentchute-rex_plan9_mips.tar.gz\n%x  %s\n", sha256.Sum256(nil), sha256.Sum256(archive), file)
	}
	l.write("github/archive", string(archive))
	l.write("github/checksums", r.sums)
	place, releases := repository, github+repository+"/releases/"
	answers := map[string]fixtureAnswer{}
	if r.moved != "" {
		place = r.moved
		answers[releases+"latest"] = fixtureAnswer{Status: 301, Location: github + place + "/releases/latest"}
	}
	answers[github+place+"/releases/latest"] = fixtureAnswer{Status: 302, Location: github + place + "/releases/tag/" + r.tag}
	answers[releases+"download/"+r.tag+"/checksums.txt"] = fixtureAnswer{Status: 302, Location: assets + "sums?sig=secret"}
	answers[releases+"download/"+r.tag+"/"+file] = fixtureAnswer{Status: 302, Location: assets + "archive?sig=secret"}
	answers[assets+"sums?sig=secret"] = fixtureAnswer{Status: 200, File: "checksums"}
	answers[assets+"archive?sig=secret"] = fixtureAnswer{Status: 200, File: "archive"}
	maps.Copy(answers, r.answers)
	data, err := json.Marshal(answers)
	l.check(err)
	l.write("github/answers.json", string(data))
}

func lines(text string) []string {
	return slices.DeleteFunc(strings.Split(text, "\n"), func(s string) bool { return s == "" })
}

// requests is every question to the network so far, such as "HEAD https://github.com/...".
func (l *updateLab) requests() []string { return lines(l.read("github/requests")) }

// rexCalls is every call of rex so far: the server, then the arguments.
func (l *updateLab) rexCalls() []string { return lines(l.read("rex.calls")) }

// wakes tells what the wake scripts did so far: "started old", "ended old", "started new".
// Old and new name the script, whoever started it.
func (l *updateLab) wakes() []string { return lines(l.read("wakes")) }

// front sets what rex names as the program in front of the pane: "self" for the program that
// asks, worked out at each call, "none", "fail" for an error, or a PID.
func (l *updateLab) front(who string) { l.t.Helper(); l.write("front", who) }

// stopAt holds a program when it gets to a point: "asset" is the first request for a file of
// the release, "refresh" the first question to rex after the exec, "wake" the end of a wake
// script that should make room for another.
func (l *updateLab) stopAt(point string) { l.t.Helper(); l.write("points/"+point, "") }

// reached waits until a program is held there.
func (l *updateLab) reached(point string) {
	l.t.Helper()
	l.until("a stop at "+point, func() bool {
		_, err := os.Stat(filepath.Join(l.dir, "points", point+".reached"))
		return err == nil
	})
}

func (l *updateLab) goOn(point string) {
	l.t.Helper()
	l.check(os.Remove(filepath.Join(l.dir, "points", point)))
	os.Remove(filepath.Join(l.dir, "points", point+".reached"))
}

// locked is true while a program holds the lock on the folder of the installed program.
func (l *updateLab) locked() bool {
	l.t.Helper()
	dir := filepath.Dir(l.target)
	_, err := os.Stat(dir)
	l.check(err)
	return held(dir)
}

const patience = 30 * time.Second

func (l *updateLab) until(what string, ok func() bool) {
	l.t.Helper()
	for end := time.Now().Add(patience); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			l.t.Fatalf("no %s within %s", what, patience)
		}
	}
}

// A run

// updateRun is a program in front of a terminal of its own, without the test or an agent
// that runs the test among its parents.
type updateRun struct {
	l    *updateLab
	run  *ptytest.Run
	pid  int
	done chan struct{} // closed when the terminal has shown everything
	lock sync.Mutex
	text []byte
	seen int // how much of text an expect has passed
}

func (l *updateLab) start(args ...string) *updateRun {
	l.t.Helper()
	return l.startCommand(l.command(l.target, args...))
}

// startCommand is start for another program, folder, environment or standard input.
func (l *updateLab) startCommand(cmd *exec.Cmd) *updateRun {
	l.t.Helper()
	l.publish()
	run, err := ptytest.Shell(cmd)
	l.check(err)
	r := &updateRun{l: l, run: run, pid: run.PID, done: make(chan struct{})}
	l.runs = append(l.runs, r)
	go func() {
		defer close(r.done)
		part := make([]byte, 4096)
		for {
			n, err := run.Terminal.Read(part)
			r.lock.Lock()
			r.text = append(r.text, part[:n]...)
			r.lock.Unlock()
			if err != nil || n == 0 {
				return
			}
		}
	}()
	return r
}

// output is everything the terminal has shown, what was typed included.
func (r *updateRun) output() string {
	r.lock.Lock()
	defer r.lock.Unlock()
	return strings.ReplaceAll(string(r.text), "\r\n", "\n")
}

// expect waits for text after what the expect before has found.
func (r *updateRun) expect(text string) {
	r.l.t.Helper()
	r.l.until(fmt.Sprintf("%q on the terminal", text), func() bool {
		out := r.output()
		at := strings.Index(out[r.seen:], text)
		if at >= 0 {
			r.seen += at + len(text)
			return true
		}
		select {
		case <-r.done:
			if !strings.Contains(r.output()[r.seen:], text) {
				r.l.t.Fatalf("the program ended without %q", text)
			}
		default:
		}
		return false
	})
}

func (r *updateRun) send(keys string) {
	r.l.t.Helper()
	_, err := r.run.Terminal.WriteString(keys)
	r.l.check(err)
}

// key types one control key, 3 for Ctrl-C and 4 for Ctrl-D.
func (r *updateRun) key(k byte) { r.l.t.Helper(); r.send(string([]byte{k})) }

// exit waits for the end and returns the exit code.
func (r *updateRun) exit() int {
	r.l.t.Helper()
	ended := make(chan error, 1)
	code := 0
	go func() {
		var err error
		code, err = r.run.Wait()
		<-r.done
		ended <- err
	}()
	select {
	case err := <-ended:
		r.l.check(err)
	case <-time.After(2 * patience):
		r.l.t.Fatalf("the program still runs after %s", 2*patience)
	}
	return code
}

// The stand-in for rex

// standInRex answers what this program asks of rex, for one server and one pane. Anything
// else is written down as UNEXPECTED and fails the test.
func standInRex(args []string) {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	l := &updateLab{dir: filepath.Dir(self)}
	for l.read("lab") == "" {
		if l.dir == "/" {
			panic("no lab above " + self)
		}
		l.dir = filepath.Dir(l.dir)
	}
	l.server, l.pane, _ = strings.Cut(l.read("lab"), "\n")
	if len(args) > 0 && args[0] == "test-config" {
		child := exec.Command(args[1], args[2:]...)
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Run(); err != nil {
			fail(err.Error())
		}
		return
	}
	server := os.Getenv("REX_SERVER")
	for len(args) > 1 && strings.HasPrefix(args[0], "-") {
		if args[0] == "-S" {
			server, args = args[1], args[1:]
		}
		args = args[1:]
	}
	call := strings.Join(args, " ")
	l.note("rex.calls", server+" "+call)
	if server != l.server {
		fail("rex: no server at " + server)
	}
	switch {
	case call == "block call -s "+l.pane+" -b "+l.pane+" process":
		l.process()
	case call == "api call server.status":
		fmt.Printf(`{"listeners":[{"endpoint":%q,"primary":true}]}`+"\n", l.server)
	case call == "ls --json":
		fmt.Println(`{"sessions":[{"session_id":"s1"}]}`)
	case call == "block ls -s s1 --json":
		fmt.Printf(`{"blocks":[{"block_id":%q,"window_id":"w1"}]}`+"\n", l.pane)
	case len(args) > 2 && args[0] == "do" && filepath.Base(args[1]) == "wake.lua":
		l.script(args)
	default:
		l.note("rex.calls", "UNEXPECTED "+call)
		fail("rex: unknown command")
	}
}

func fail(text string) {
	fmt.Fprintln(os.Stderr, text)
	os.Exit(1)
}

func (l *updateLab) note(name, line string) {
	f, err := os.OpenFile(filepath.Join(l.dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	f.WriteString(line + "\n")
}

// pause holds the stand-in while the test wants it, see stopAt.
func (l *updateLab) pause(point string) {
	hold := filepath.Join(l.dir, "points", point)
	if _, err := os.Stat(hold); err != nil {
		return
	}
	os.WriteFile(hold+".reached", nil, 0o600)
	for err := error(nil); err == nil; _, err = os.Stat(hold) {
		time.Sleep(5 * time.Millisecond)
	}
}

func (l *updateLab) process() {
	pid := strconv.Itoa(os.Getppid())
	// The program asks the same before and after the exec. Only its command line differs.
	if out, err := exec.Command("/bin/ps", "-ww", "-o", "args=", "-p", pid).Output(); err == nil && strings.HasSuffix(strings.TrimSpace(string(out)), " refresh") {
		l.pause("refresh")
	}
	switch who := l.read("front"); who {
	case "self":
	case "none":
		fmt.Println(`{}`)
		return
	case "fail":
		fail("rex: the server does not answer")
	default:
		pid = who
	}
	fmt.Printf(`{"foreground":{"name":"agentchute-rex","cwd":%q,"pid":%s},"ancestors":[{"name":"-zsh","cwd":%q}]}`+"\n", l.dir, pid, l.dir)
}

// script stands in for the running wake script. Like the real one it holds the lock it
// inherited, says that it watches, and ends when the token names another start.
func (l *updateLab) script(args []string) {
	option := map[string]string{}
	for _, arg := range args[2:] {
		name, value, _ := strings.Cut(arg, "=")
		option[name] = value
	}
	if option["host"] != "" {
		l.note("rex.calls", "UNEXPECTED wake script for the host "+option["host"])
		fail("no host in this lab")
	}
	data, err := os.ReadFile(args[1])
	if err != nil {
		fail(err.Error())
	}
	kind := "new"
	if strings.Contains(string(data), olderScript) {
		kind = "old"
	}
	line := "started " + kind
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGHUP} {
		if signal.Ignored(s) {
			line += ", deaf to " + s.String()
		}
	}
	l.note("wakes", line)
	fmt.Println("watching", option["id"], l.server)
	for {
		if _, err := os.Stat(filepath.Join(l.dir, "stop")); err == nil {
			return
		}
		if token, _ := os.ReadFile(option["token"]); string(token) != option["id"] {
			l.pause("wake")
			l.note("wakes", "ended "+kind)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
