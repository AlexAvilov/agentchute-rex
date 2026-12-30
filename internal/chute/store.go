package chute

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

var paneID = regexp.MustCompile(`^block:[a-zA-Z0-9-]+$`)
var mailID = regexp.MustCompile(`^[a-f0-9]{32}$`)

const retention = 7 * 24 * time.Hour

type Address struct {
	Pane string `json:"pane"`
	Team string `json:"team"`
}

type member struct {
	Address      `json:"-"`
	Host         string    `json:"host,omitempty"`
	PID          int       `json:"pid"`
	Started      string    `json:"started,omitempty"`
	Worktree     string    `json:"worktree,omitempty"`
	Program      string    `json:"program"`
	Launch       string    `json:"launch"`
	Name         string    `json:"name"`
	AutoName     bool      `json:"auto_name,omitempty"`
	Cues         int       `json:"cues,omitempty"`
	CueID        string    `json:"cue_id,omitempty"`
	MissingSince time.Time `json:"missing_since,omitzero"`
}

func (m *member) matches(agent Agent) bool {
	return m != nil && m.PID == agent.PID && m.Started == agent.Started && m.Program == agent.Program
}

// Members saved before cue IDs were introduced can still have a count.
func (m *member) cueID() string {
	if m.Cues > 0 && m.CueID == "" {
		return "legacy"
	}
	return m.CueID
}

func (m *member) resetCues() {
	m.Cues = 0
	m.CueID = ""
}

type pointer struct {
	Host    string    `json:"host,omitempty"`
	Changed time.Time `json:"changed,omitzero"`
	Team    string    `json:"team"`
	Left    bool      `json:"left,omitempty"`
	Outside string    `json:"outside,omitempty"`
}

func (p pointer) active() bool { return !p.Left && p.Outside == "" }

type message struct {
	Fingerprint string    `json:"fingerprint,omitempty"`
	Receipt     string    `json:"receipt,omitempty"`
	Revision    string    `json:"revision,omitempty"`
	ID          string    `json:"id"`
	From        Address   `json:"from"`
	Name        string    `json:"name"`
	To          Address   `json:"to"`
	Sent        time.Time `json:"sent"`
	Body        string    `json:"body"`
	Ask         bool      `json:"ask,omitempty"`
	ReplyBy     time.Time `json:"reply_by,omitzero"`
	ReplyTo     string    `json:"reply_to,omitempty"`
	Original    string    `json:"original,omitempty"`
	ResendOf    string    `json:"resend_of,omitempty"`
	Answers     string    `json:"answers,omitempty"`
	ResetCue    string    `json:"reset_cue,omitempty"`
	Shown       bool      `json:"shown,omitempty"`
	Reminded    bool      `json:"reminded,omitempty"`
}

type store struct {
	host, remoteTeam string
	home             string
	now              time.Time
	members          map[string]*member
	pointers         map[string]pointer
	teams            []string
	blocked          map[string]error
	mail             []*message
	answered         map[askKey]bool
	windows          map[string]string
	warn             io.Writer
}

// All clients of one local server share a lock, including cross-folder sends.
// Never wait for a Rex process or read a sender's stdin while holding it.
func locked(home string, fn func() error) error {
	f, err := lockFile(home, "store.lock")
	if err != nil {
		return err
	}
	defer f.Close()
	return fn()
}

func lockFile(home, name string) (*os.File, error) {
	if err := privateDir(home); err != nil {
		return nil, err
	}
	if err := privateDir(filepath.Join(home, "panes")); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(home, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func save(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return replace(path, append(data, '\n'), 0600)
}

func load(path string, value any) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (s *store) pointerPath(pane string) string { return filepath.Join(s.home, "panes", pane) }
func (a Address) memberPath() string            { return filepath.Join(a.Team, folder, "team", a.Pane) }
func (a Address) inbox() string                 { return filepath.Join(a.Team, folder, "mail", a.Pane) }
func (m *member) save() error                   { return save(m.memberPath(), m) }
func (msg *message) save() error                { return save(filepath.Join(msg.To.inbox(), msg.ID), msg) }

// Only init enrolls a folder on this machine. A checkout cannot enroll itself.
func (s *store) loadTeams(repair bool) error {
	path := filepath.Join(s.home, "teams.json")
	err := load(path, &s.teams)
	if os.IsNotExist(err) {
		return nil
	}
	var syntax *json.SyntaxError
	var wrongType *json.UnmarshalTypeError
	if err != nil && !errors.As(err, &syntax) && !errors.As(err, &wrongType) {
		return err
	}
	if err == nil && s.teams != nil {
		return nil
	}
	if !repair {
		return fmt.Errorf("invalid team list %q, run agentchute-rex init in each team folder", path)
	}
	fmt.Fprintf(s.warn, "Replacing damaged %q. Run agentchute-rex init in each other team folder.\n", path)
	s.teams = nil
	return nil
}

// Use the registered spelling for addresses even when the filesystem
// accepts several spellings of the same folder.
func (s *store) enrolled(dir string) string {
	if slices.Contains(s.teams, dir) {
		return dir
	}
	if info, err := os.Stat(dir); err == nil {
		for _, team := range s.teams {
			if other, err := os.Lstat(team); err == nil && os.SameFile(info, other) {
				return team
			}
		}
	}
	return ""
}

func (s *store) load(clean bool) error {
	s.members = make(map[string]*member)
	s.pointers = make(map[string]pointer)
	entries, err := os.ReadDir(filepath.Join(s.home, "panes"))
	if err != nil {
		return err
	}
	if err := s.loadTeams(false); err != nil {
		return err
	}
	for _, entry := range entries {
		id := entry.Name()
		if !paneID.MatchString(id) {
			continue
		}
		var p pointer
		valid := load(s.pointerPath(id), &p) == nil && filepath.IsAbs(p.Team)
		if valid {
			s.pointers[id] = p
		}
		if clean && (!valid || p.Outside != "") {
			if err := s.expireByModTime(s.pointerPath(id), entry); err != nil {
				return err
			}
		}
	}
	// An unsafe team must not prevent other teams from receiving mail.
	s.blocked = make(map[string]error)
	for _, team := range s.teams {
		if !filepath.IsAbs(team) {
			continue
		}
		// A team on a disconnected volume can come back with all its mail.
		if info, err := os.Lstat(team); err != nil || !info.IsDir() {
			s.blocked[team] = fmt.Errorf("team folder %q is unavailable", team)
			continue
		}
		if err := checkTeam(filepath.Join(team, folder)); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			s.blocked[team] = err
			if clean {
				fmt.Fprintln(s.warn, err)
			}
			continue
		}
		before := len(s.mail)
		if err := s.readMail(team, clean); err != nil {
			s.blocked[team] = err
			s.mail = s.mail[:before]
			if clean {
				fmt.Fprintf(s.warn, "mail in %q: %v\n", team, err)
			}
		}
	}
	for id, p := range s.pointers {
		if !p.active() || s.blocked[p.Team] != nil || !slices.Contains(s.teams, p.Team) {
			continue
		}
		m := &member{Address: Address{id, p.Team}}
		err := load(m.memberPath(), m)
		if os.IsNotExist(err) {
			delete(s.pointers, id)
			if clean {
				if err := os.Remove(s.pointerPath(id)); err != nil {
					return err
				}
			}
			continue
		}
		if err != nil || !validName.MatchString(m.Name) {
			if clean {
				fmt.Fprintf(s.warn, "cannot read membership for %s\n", id)
			}
			continue
		}
		s.members[id] = m
	}
	slices.SortFunc(s.mail, func(a, b *message) int {
		if order := a.Sent.Compare(b.Sent); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	s.answered = make(map[askKey]bool)
	asks := make(map[string]*message)
	for _, m := range s.mail {
		if m.Ask {
			asks[m.ID] = m
		}
		// A send can be interrupted after publishing the message but before
		// resetting the recipient's counter. The new mail still gets a cue.
		if dst := s.members[m.To.Pane]; dst != nil && dst.Address == m.To &&
			m.ResetCue != "" && m.ResetCue == dst.cueID() {
			dst.Cues, dst.CueID = 0, m.ResetCue
		}
	}
	for _, r := range s.mail {
		if r.ReplyTo == "" {
			continue
		}
		id := r.Answers
		if id == "" { // Replies written before the original ID was saved.
			id = r.ReplyTo
			if ask := asks[id]; ask != nil && ask.From == r.To && ask.To == r.From {
				id = ask.key().id
			}
		}
		s.answered[askKey{r.To, r.From, id}] = true
	}
	return nil
}

// Damaged records and unreported departures have no creation timestamp.
func (s *store) expireByModTime(path string, file os.DirEntry) error {
	if info, err := file.Info(); err == nil && info.Mode().IsRegular() && s.now.Sub(info.ModTime()) >= retention {
		return os.Remove(path)
	}
	return nil
}

func (s *store) readMail(team string, clean bool) error {
	dir := filepath.Join(team, folder, "mail")
	panes, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, pane := range panes {
		if !paneID.MatchString(pane.Name()) {
			continue
		}
		dst := Address{pane.Name(), team}
		if err := checkTeamDir(dst.inbox()); err != nil {
			return err
		}
		files, err := os.ReadDir(dst.inbox())
		if err != nil {
			return err
		}
		for _, file := range files {
			if !mailID.MatchString(file.Name()) {
				continue
			}
			path := filepath.Join(dst.inbox(), file.Name())
			var m message
			if err := load(path, &m); err != nil || m.ID != file.Name() || m.To != dst ||
				!paneID.MatchString(m.From.Pane) || !filepath.IsAbs(m.From.Team) ||
				!validName.MatchString(m.Name) || m.Sent.IsZero() ||
				(m.ReplyTo != "" && !mailID.MatchString(m.ReplyTo)) ||
				(m.ResendOf != "" && !mailID.MatchString(m.ResendOf)) ||
				(m.Answers != "" && !mailID.MatchString(m.Answers)) ||
				(m.Original != "" && !mailID.MatchString(m.Original)) {
				if clean {
					if err := s.expireByModTime(path, file); err != nil {
						return err
					}
				}
				continue
			}
			if s.now.Sub(m.Sent) >= retention {
				if clean {
					if err := os.Remove(path); err != nil {
						return err
					}
				}
				continue
			}
			s.mail = append(s.mail, &m)
		}
	}
	return nil
}

func (s *store) active() []*member {
	// A moving tab can disappear from a snapshot. Only scan drops members.
	members := make([]*member, 0, len(s.members))
	for _, m := range s.members {
		members = append(members, m)
	}
	slices.SortFunc(members, func(a, b *member) int {
		if a.Name == b.Name {
			return strings.Compare(a.Pane, b.Pane)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return members
}

// For a missing pane, keep its pointer until the team file is gone.
// The next scan can retry a read-only team, and load can clean a dangling
// pointer. An explicit leave or a move has its own ordering below.
func (s *store) dropMissing(m *member) error {
	if err := os.Remove(m.memberPath()); err != nil {
		return err
	}
	delete(s.members, m.Pane)
	delete(s.pointers, m.Pane)
	return os.Remove(s.pointerPath(m.Pane))
}

func (s *store) remove(m *member, keep pointer) error {
	path := s.pointerPath(m.Pane)
	if keep.Team != "" {
		if err := save(path, keep); err != nil {
			return err
		}
		s.pointers[m.Pane] = keep
	} else if err := os.Remove(path); err != nil {
		return err
	}
	delete(s.members, m.Pane)
	return os.Remove(m.memberPath())
}
