package chute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"
)

// Only home knows the team paths. Home is a random identifier for this
// pairing, not a path or a credential. ID is Rex's persistent host_id.
type host struct {
	ID, Home, Socket, Build string
	Dirs                    map[string]string
}
type hosts map[string]host
type awayList struct {
	Home string
	Dirs []string
}

func readHosts(home string) (hosts, error) {
	h := hosts{}
	err := load(filepath.Join(home, "hosts.json"), &h)
	if os.IsNotExist(err) {
		return hosts{}, nil
	}
	if err == nil && h == nil {
		return nil, errors.New("invalid hosts.json")
	}
	return h, err
}

func (m *member) inFront(front Agent) bool {
	if m != nil && m.Host != "" {
		return m.Program == front.Program && m.PID == front.PID
	}
	return m.matches(front)
}

func transportError(err error) bool {
	var exit *exec.ExitError
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &exit) && exit.ExitCode() == 4)
}

var errHostChanged = errors.New("Rex host_id changed, check the host label")

func (c Client) identity(want string) (string, error) {
	var status struct {
		ID string `json:"host_id"`
	}
	if err := c.run(&status, "api", "call", "server.status"); err != nil {
		return "", err
	}
	if status.ID == "" || want != "" && status.ID != want {
		return "", errHostChanged
	}
	return status.ID, nil
}

func (a App) at(name string) (Rex, error) {
	if name == "" {
		return a.Rex, nil
	}
	h, ok := a.hosts[name]
	if !ok {
		return nil, fmt.Errorf("host %q is not configured", name)
	}
	c := Client{Server: name, Remote: true}
	_, err := c.identity(h.ID)
	return c, err
}

// A process can chdir after joining. Pin both local and away decisions
// when this server hosts remote teams, including for the local adopt pass.
type route struct {
	Program, Started, Dir, Home string
	PID                         int
}

func (a App) route(q *request) (string, error) {
	path := filepath.Join(a.Home, "away.json")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return "", nil
	}
	var r route
	err := locked(a.Home, func() error {
		var away awayList
		if err := load(path, &away); err != nil {
			return err
		}
		file := filepath.Join(a.Home, "panes", q.Pane+".route")
		folders := store{teams: away.Dirs}
		c := q.Caller
		if err := load(file, &r); err == nil {
			if r.Program == c.Program && r.PID == c.PID && r.Started == c.Started {
				// An idle pane can predate setup. Only an explicit join may
				// enroll its original, previously unregistered launch folder.
				if r.Home == "" && q.Cmd == "join" {
					if dir := folders.enrolled(r.Dir); dir != "" {
						r.Dir, r.Home = dir, away.Home
						return save(file, r)
					}
				}
				if r.Home != "" && (away.Home != r.Home || !slices.Contains(away.Dirs, r.Dir)) {
					return errors.New("remote folder is no longer connected")
				}
				return nil
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		r = route{Program: c.Program, Started: c.Started, PID: c.PID, Dir: c.Dir}
		// A local member may predate the first away folder.
		var p pointer
		if load(filepath.Join(a.Home, "panes", q.Pane), &p) == nil && p.active() {
			m := member{Address: Address{q.Pane, p.Team}}
			if load(m.memberPath(), &m) == nil && m.matches(c) {
				r.Dir = m.Launch
			}
		}
		if dir := folders.enrolled(r.Dir); dir != "" {
			r.Dir, r.Home = dir, away.Home
		}
		return save(file, r)
	})
	q.Caller.Dir = r.Dir
	return r.Home, err
}

// Called under store.lock. Re-read the mapping so removal while a request
// was in flight cannot resurrect a member. A request never names its team.
func (a App) authorize(s *store, q request) error {
	h, err := readHosts(a.Home)
	if err != nil {
		return err
	}
	link := h[a.origin]
	team := link.Dirs[q.Caller.Dir]
	if link.Home != a.hosts[a.origin].Home || team == "" || !slices.Contains(s.teams, team) {
		return errors.New("remote folder is not connected to this home")
	}
	if err := s.blocked[team]; err != nil {
		return err
	}
	if err := checkTeam(filepath.Join(team, folder)); err != nil {
		return err
	}
	if (q.Cmd == "join" || q.Cmd == "leave") && (s.pointers[q.Pane].Changed.After(a.greeted) || s.now.Sub(a.greeted) > 10*time.Second) {
		return errors.New("stale remote membership request")
	}
	me := s.members[q.Pane]
	if q.Cmd != "join" && (!me.matches(q.Caller) || me.Team != team || me.Launch != q.Caller.Dir) {
		return errors.New("remote pane is not joined with this process")
	}
	if me.matches(q.Caller) && me.Launch != q.Caller.Dir {
		return errors.New("remote agent cannot change folders")
	}
	s.remoteTeam = team
	return nil
}
