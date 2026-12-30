// Package wake starts the wake script that Rex runs.
package wake

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AlexAvilov/agentchute-rex/internal/lock"
)

//go:embed wake.lua
var script []byte

// Status reports an absent script without starting one. A held lock only
// says a script or its launcher is present, not when it last checked mail.
func Status(home string) error {
	held, err := lock.Held(filepath.Join(home, "wake.lock"))
	if err != nil || held {
		return err
	}
	return errors.New("no wake script is running, check the Rex configuration")
}

// Start makes sure that a wake script runs, and says so when none does. home is the
// machine-wide folder, program the full path of agentchute-rex. Extra arguments go to the
// script as key=value.
//
// A script holds the lock for as long as it runs, so there is never more than one. With
// replace, a new one takes the place of the one that runs. That is for the wake command,
// which one line in Rex's config calls at each start and reload:
// rex.exec({ "/full/path/agentchute-rex", "wake" })
//
// Nothing is ever killed. The new start writes its ID to wake.token, and a script that finds
// another ID there than its own ends by itself. Rex waits for what its config calls, so a
// process in the background waits for that end: this program again, with the ID in waiterID.
func Start(home, program string, replace bool, args ...string) error {
	rex, err := FindRex()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(home, "wake.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()

	s := start{home: home, rex: rex, id: "t" + rand.Text(), lock: lock}
	fromConfig := rexParent() != ""
	limit := time.Now().Add(2 * time.Second)
	if waiter := strings.Fields(os.Getenv(waiterID)); len(waiter) > 0 {
		os.Unsetenv(waiterID)
		s.id, args = waiter[0], waiter[1:]
		if mine, err := s.takeOver(); !mine {
			return err
		}
		_, err := s.launch(program, args)
		return err
	}
	for {
		free, err := s.take()
		if err != nil {
			return err
		}
		if free {
			break
		}
		if replace {
			if err := s.background(program, args); err != nil || fromConfig {
				return err
			}
			// The running script checks for a successor every five seconds.
			// Only an interactive replacement waits for that poll and startup.
			limit = time.Now().Add(10 * time.Second)
			for !s.watching(s.id) {
				if time.Now().After(limit) {
					return errors.New("the new wake script waits for the one before to end, see " + s.file("wake.log"))
				}
				time.Sleep(20 * time.Millisecond)
			}
			return nil
		}
		// A concurrent who briefly holds a shared lock. A stale log line
		// counts only while an exclusive holder prevents a shared probe.
		if s.watching("") && Status(home) == nil {
			return nil // already running
		}
		if time.Now().After(limit) {
			return errors.New("another wake script holds the lock but does not run, see " + s.file("wake.log"))
		}
		time.Sleep(20 * time.Millisecond)
	}

	cmd, err := s.launch(program, args)
	if err != nil || fromConfig {
		return err // Rex answers the script only after its config has run
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	for !s.watching(s.id) {
		if time.Now().After(limit) {
			return errors.New("the wake script was started, but Rex has not answered it yet, see " + s.file("wake.log"))
		}
		select {
		case err := <-ended:
			return fmt.Errorf("the wake script did not start: %w: %s", err, strings.TrimSpace(s.read("wake.log")))
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil
}

const waiterID = "AGENTCHUTE_REX_WAITER"

type start struct {
	home, rex, id string
	lock          *os.File
}

func (s start) file(name string) string { return filepath.Join(s.home, name) }

func (s start) read(name string) string {
	data, _ := os.ReadFile(s.file(name))
	return string(data)
}

// watching is true when the script with this ID has had its first answer from Rex. An empty
// ID stands for any script.
func (s start) watching(id string) bool {
	return strings.HasPrefix(s.read("wake.log"), "watching "+id)
}

func (s start) take() (bool, error) {
	err := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// takeOver has the running script end and waits for that, however long it takes. It is
// false when the running script may stay, or when a newer start waits.
func (s start) takeOver() (bool, error) {
	mine := ""
	for tries := 0; mine == ""; tries++ {
		if free, err := s.take(); free || err != nil {
			return free, err
		}
		if tries == 60 {
			return false, errors.New("no answer from Rex for a minute, so the wake script from before may stay")
		}
		if mine = s.address(); mine == "" {
			time.Sleep(time.Second)
		}
	}
	// A script ends with its server. So one that belongs to another address has a server that
	// still runs, and one home folder cannot serve two.
	first, _, _ := strings.Cut(s.read("wake.log"), "\n")
	if words := strings.Fields(first); len(words) == 3 && words[2] != mine {
		return false, fmt.Errorf("the wake script for %s runs and stays, so there is none for %s", words[2], mine)
	}
	if err := os.WriteFile(s.file("wake.token"), []byte(s.id), 0o600); err != nil {
		return false, err
	}
	fmt.Println("waiting for this wake script to end, a new one starts then")
	for {
		free, err := s.take()
		if err != nil || s.read("wake.token") != s.id {
			return false, err
		}
		if free {
			return true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// address is where the server listens, in its own words. However it was called, that is the
// same for the same server. Empty when it does not answer.
func (s start) address() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, s.rex, append(server(), "api", "call", "server.status")...).Output()
	var status struct {
		Listeners []struct {
			Endpoint string
			Primary  bool
		}
	}
	if err != nil || json.Unmarshal(out, &status) != nil {
		return ""
	}
	for _, l := range status.Listeners {
		if l.Primary {
			return l.Endpoint
		}
	}
	return ""
}

func server() []string {
	argv := []string{"--autostart=false"}
	if server := os.Getenv("AGENTCHUTE_REX_SERVER"); server != "" {
		argv = append(argv, "-S", server)
	}
	return argv
}

// background leaves the waiting to this program in a process of its own.
func (s start) background(program string, args []string) error {
	out, err := os.OpenFile(s.file("wake.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	operation := []string{"wake"}
	for _, arg := range args {
		if name, ok := strings.CutPrefix(arg, "host="); ok {
			operation = []string{"watch", name}
		}
	}
	cmd := s.command(out, program, operation...)
	cmd.Env = append(cmd.Env, waiterID+"="+strings.Join(append([]string{s.id}, args...), " "))
	return cmd.Start()
}

// launch starts the script. Only the holder of the lock may call it.
func (s start) launch(program string, args []string) (*exec.Cmd, error) {
	if err := os.WriteFile(s.file("wake.token"), []byte(s.id), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(s.file("wake.lua"), script, 0o600); err != nil {
		return nil, err
	}
	out, err := os.OpenFile(s.file("wake.log"), os.O_CREATE|os.O_TRUNC|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	argv := append(server(), "do", s.file("wake.lua"), "--all", "program="+program, "id="+s.id, "token="+s.file("wake.token"))
	cmd := s.command(out, s.rex, append(argv, args...)...)
	// The script inherits the lock and holds it until it exits, however it exits.
	cmd.ExtraFiles = []*os.File{s.lock}
	return cmd, cmd.Start()
}

// command runs apart from the caller, which may be a pane or Rex itself.
func (s start) command(out *os.File, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = s.home
	cmd.Env = append(withoutPane(os.Environ()), "PATH="+filepath.Dir(s.rex)+":"+os.Getenv("PATH"))
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// FindRex falls back to the program that called us. The Mac app starts the server by its
// full path, and with a PATH that does not have rex.
func FindRex() (string, error) {
	rex, err := exec.LookPath("rex")
	if err == nil {
		return rex, nil
	}
	if rex := rexParent(); filepath.IsAbs(rex) {
		return rex, nil
	}
	return "", err
}

// rexParent is Rex as it was started, by path or by name, when its config or a script in it
// runs us.
func rexParent() string {
	out, _ := exec.Command("/bin/ps", "-o", "comm=", "-p", strconv.Itoa(os.Getppid())).Output()
	if caller := strings.TrimSpace(string(out)); filepath.Base(caller) == "rex" {
		return caller
	}
	return ""
}

// withoutPane drops the caller's pane: the script serves every pane.
func withoutPane(env []string) []string {
	var kept []string
	for _, v := range env {
		if !strings.HasPrefix(v, "REX_BLOCK=") && !strings.HasPrefix(v, "REX_SESSION=") {
			kept = append(kept, v)
		}
	}
	return kept
}

// Invite runs only the fixed invitation branch of the same script, against
// the selected host. The wake loop can be restarting concurrently.
func Invite(dir, server, id, pane, provider string, pid int) error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	app := provider
	if app == "claude" {
		app = "claude-code"
	}
	f, err := os.CreateTemp(dir, "invite-*.lua")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(script)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "rex", "--autostart=false", "-S", server, "do", f.Name(), "--all", "invite="+pane, "app="+app, "provider="+provider, "host="+server, "program="+program, "hostid="+id, "pid="+strconv.Itoa(pid))
	cmd.Env = withoutPane(os.Environ())
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	// wake.lua's invitation exits are independent of log and command text.
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 21:
			return fmt.Errorf("pane %s was not at rest in time, inspect rex -S %s capture -b %s", pane, server, pane)
		case 22:
			return fmt.Errorf("invitation interrupted: %s", out)
		}
	}
	return fmt.Errorf("invitation: %w: %s", err, out)
}
