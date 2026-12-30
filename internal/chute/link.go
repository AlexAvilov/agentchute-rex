package chute

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/AlexAvilov/agentchute-rex/internal/lock"
)

func (h host) dir(home string) string {
	return filepath.Join(home, fmt.Sprintf("link-%x", sha256.Sum256([]byte(h.ID)))[:17])
}

func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if held, e := lock.Held(path); e == nil && !held {
				time.Sleep(20 * time.Millisecond)
				continue
			}
		}
		f.Close()
		return nil, err
	}
}

func running(dir string) bool {
	held, _ := lock.Held(filepath.Join(dir, "link.lock"))
	return held
}

// The link outlives updates. Resolve the program afresh for both commands
// it starts, even if the executable that launched the link has been deleted.
func linkProgram(dir string) (string, error) {
	var program string
	if err := load(filepath.Join(dir, "program.json"), &program); err != nil {
		return "", err
	}
	info, err := os.Stat(program)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("cannot execute %q", program)
	}
	return program, nil
}

func (a App) reportLink(name string, out io.Writer) {
	d := a.hosts[name].dir(a.Home)
	if !running(d) {
		fmt.Fprintln(out, name, "no link running, run agentchute-rex wake")
	} else if _, err := linkProgram(d); err != nil {
		fmt.Fprintln(out, name, err, "run agentchute-rex wake")
	}
	if msg, _ := os.ReadFile(filepath.Join(d, "problem")); len(msg) > 0 {
		fmt.Fprintln(out, name, string(msg))
	}
	if a.WakeStatus != nil && a.WakeStatus(d) != nil {
		fmt.Fprintln(out, name, "no remote wake script running, see", filepath.Join(d, "wake.log"))
	}
}

func background(dir string, args ...string) error {
	path, err := linkProgram(dir)
	if err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, "link.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "REX_BLOCK=", "REX_SESSION=", "OSC7577_TOKEN=", "AGENTCHUTE_REX_WAITER=")
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func (a App) startLinks(replace bool) {
	for name, h := range a.hosts {
		d := h.dir(a.Home)
		err := privateDir(d)
		if err == nil {
			start := !running(d)
			_, programErr := linkProgram(d)
			refresh := replace || programErr != nil
			if start || refresh {
				var path string
				path, err = os.Executable()
				if err == nil {
					err = save(filepath.Join(d, "program.json"), path)
				}
			}
			if err == nil && start {
				err = background(d, "link", name)
			}
			if refresh && err == nil && a.WakeStatus != nil && a.WakeStatus(d) == nil {
				err = background(d, "watch", name, "replace")
			}
		}
		if err != nil {
			fmt.Fprintln(a.Err, name, err)
		}
	}
}

// A killed link can leave both its forward and its wake script alive.
// Use the same socket on restart and reuse only that exact forward.
type forward struct {
	Session                string `json:"session_id"`
	Block                  string `json:"block_id"`
	Listen, Connect, State string
}

func (c Client) forward(h host, here string) (forward, error) {
	var list struct{ Forwards []forward }
	if err := c.run(&list, "forward", "ls", "--all", "--json"); err != nil {
		return forward{}, err
	}
	for _, f := range list.Forwards {
		if f.Listen == h.Socket {
			if f.Connect != here {
				return forward{}, fmt.Errorf("another home holds %s, check before freeing with rex -S %s forward close -s %s %s", h.Socket, c.Server, f.Session, f.Block)
			}
			return f, nil
		}
	}
	return forward{}, nil
}

func (c Client) session() (string, error) {
	type session struct {
		ID string `json:"session_id"`
	}
	var list struct{ Sessions []session }
	if err := c.run(&list, "ls", "--json"); err != nil {
		return "", err
	}
	if len(list.Sessions) > 0 {
		return list.Sessions[0].ID, nil
	}
	var s session
	err := c.run(&s, "new", "agentchute-rex", "--json")
	return s.ID, err
}

func (a App) link(name string, h host) error {
	dir := h.dir(a.Home)
	lock, err := tryLock(filepath.Join(dir, "link.lock"))
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	path := filepath.Join(dir, "in")
	os.Remove(path)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := os.Chmod(path, 0600); err != nil {
		return err
	}
	go func() {
		for {
			conn, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			f, err := conn.File()
			conn.Close()
			if err != nil {
				continue
			}
			program, err := linkProgram(dir)
			if err != nil {
				f.Close()
				continue
			}
			cmd := exec.Command(program, "handle", name)
			cmd.ExtraFiles = []*os.File{f}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err == nil {
				go cmd.Wait()
			} else {
				fmt.Fprintln(a.Err, err)
			}
			f.Close()
		}
	}()
	client := Client{Server: name, Remote: true}
	var child *exec.Cmd
	done := make(chan error, 1)
	defer func() {
		if child != nil {
			child.Process.Kill()
		}
	}()
	ensure := func() error {
		if _, err := client.identity(h.ID); err != nil {
			// A label now naming a different server is not a reconnect.
			if errors.Is(err, errHostChanged) && child != nil {
				child.Process.Kill()
			}
			return err
		}
		if a.WakeStatus != nil && a.WakeStatus(dir) != nil {
			if err := background(dir, "watch", name); err != nil {
				return err
			}
		}
		if child != nil {
			return nil
		}
		f, err := client.forward(h, path)
		if err != nil || f.State == "active" {
			return err
		}
		sid := f.Session
		if sid == "" {
			sid, err = client.session()
			if err != nil {
				return err
			}
		}
		cmd := exec.Command("rex", "--autostart=false", "-S", name, "forward", "new", "-s", sid, "-R", h.Socket+":"+path)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return err
		}
		child = cmd
		go func() { done <- cmd.Wait() }()
		return nil
	}
	problem := filepath.Join(dir, "problem")
	var next time.Time
	for {
		// Removal is local and should not wait for the next network probe.
		current, err := readHosts(a.Home)
		if err == nil && (current[name].Home != h.Home || current[name].Socket != h.Socket) {
			return nil
		}
		if !time.Now().Before(next) {
			if err == nil {
				err = ensure()
			}
			if err != nil {
				replace(problem, []byte(err.Error()), 0600)
				next = time.Now().Add(2 * time.Second)
			} else {
				os.Remove(problem)
				next = time.Now().Add(10 * time.Second)
			}
		}
		select {
		case err := <-done:
			child = nil
			if err != nil {
				replace(problem, []byte("forward stopped: "+err.Error()), 0600)
			}
			next = time.Now().Add(time.Second)
		case <-time.After(time.Second):
		}
	}
}

func (a App) remoteCommand(cmd string, args []string) error {
	switch cmd {
	case "remote":
		return a.remote(args)
	case "host-setup":
		return a.hostSetup(args)
	case "ping":
		var away awayList
		if err := load(filepath.Join(a.Home, "away.json"), &away); err != nil {
			return err
		}
		return a.callHome(away.Home, request{Cmd: "ping"})
	}
	if len(args) < 1 || a.hosts[args[0]].ID == "" {
		return errors.New("unknown remote host")
	}
	name := args[0]
	h := a.hosts[name]
	switch cmd {
	case "link":
		return a.link(name, h)
	case "handle":
		file := os.NewFile(3, "connection")
		conn, err := net.FileConn(file)
		file.Close()
		if err != nil {
			return err
		}
		a.origin = name
		return a.handle(conn)
	case "watch":
		if _, err := a.at(name); err != nil {
			return err
		}
		if strings.ContainsAny(name, " \t\n") {
			return errors.New("invalid host")
		}
		os.Setenv("AGENTCHUTE_REX_SERVER", name)
		program, err := os.Executable()
		if err != nil {
			return err
		}
		return a.Wake(h.dir(a.Home), program, len(args) > 1, "host="+name, "hostid="+h.ID)
	}
	return errors.New(usage)
}
