package chute

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const cueLimit = 3

type candidate struct {
	Pane    string `json:"pane"`
	New     int    `json:"new"`
	Overdue int    `json:"overdue"`
	Cues    int    `json:"cues"`
}

func (s *store) counts(me *member, eligibleOnly bool) candidate {
	result := candidate{Pane: me.Pane, Cues: me.Cues}
	for _, m := range s.mail {
		if m.To == me.Address && !m.Shown && (!eligibleOnly || s.now.Sub(m.Sent) >= 3*time.Second) {
			result.New++
		}
		if m.From == me.Address && s.overdue(m) && (!eligibleOnly || !m.Reminded) {
			result.Overdue++
		}
	}
	return result
}

func (s *store) eligible(m *member) candidate {
	if m.MissingSince.IsZero() && m.Cues < cueLimit {
		if c := s.counts(m, true); c.New > 0 || c.Overdue > 0 {
			return c
		}
	}
	return candidate{}
}

// Keep the same warning on successive scans. Temporary filenames change on
// every attempt, even when the directory and the cause have not changed.
func (s *store) warnMember(action string, m *member, err error) {
	dir := filepath.Dir(m.memberPath())
	var path *os.PathError
	var link *os.LinkError
	switch {
	case errors.As(err, &path):
		dir, err = filepath.Dir(path.Path), path.Err
	case errors.As(err, &link):
		dir, err = filepath.Dir(link.New), link.Err
	}
	fmt.Fprintf(s.warn, "%s %s in %q: %v\n", action, m.Pane, dir, err)
}

func (s *store) scan(out io.Writer, started time.Time) error {
	// During server restoration an empty list is not evidence of mass departure.
	if len(s.windows) == 0 {
		return json.NewEncoder(out).Encode([]candidate{})
	}
	// A transfer can look like a close. Measure from the first snapshot's
	// end to the next one's start so a slow scan cannot count as the gap.
	for _, m := range s.active() {
		if m.Host != s.host {
			continue
		}
		_, exists := s.windows[m.Pane]
		switch {
		case exists && !m.MissingSince.IsZero():
			m.MissingSince = time.Time{}
		case !exists && m.MissingSince.IsZero():
			m.MissingSince = s.now
		case !exists && started.Sub(m.MissingSince) >= 3*time.Second:
			if err := s.dropMissing(m); err != nil {
				s.warnMember("remove", m, err)
			}
			continue
		default:
			continue
		}
		if err := m.save(); err != nil {
			s.warnMember("update", m, err)
			// Keep this pane out of the result until its presence is saved.
			delete(s.members, m.Pane)
		}
	}
	pending := []candidate{}
	for _, m := range s.active() {
		if m.Host != s.host {
			continue
		}
		if c := s.eligible(m); c.Pane != "" {
			pending = append(pending, c)
		}
	}
	return json.NewEncoder(out).Encode(pending)
}

func (s *store) cued(pane string) error {
	m := s.members[pane]
	if m == nil || m.Host != s.host {
		return fmt.Errorf("pane gone: %s", pane)
	}
	c := s.counts(m, true)
	if c.New == 0 && c.Overdue == 0 {
		return nil
	}
	for _, msg := range s.mail {
		if msg.From == m.Address && s.overdue(msg) && !msg.Reminded {
			msg.Reminded = true
			if err := msg.save(); err != nil {
				return err
			}
		}
	}
	if m.Cues < cueLimit {
		m.Cues++
	}
	m.CueID = rand.Text()
	return m.save()
}

func (a App) who(s *store) error {
	if a.WakeStatus != nil {
		if err := a.WakeStatus(a.Home); err != nil {
			fmt.Fprintln(a.Err, "wake:", err)
		}
	}
	for name, h := range a.hosts {
		for _, team := range h.Dirs {
			if team == s.members[a.Pane].Team {
				a.reportLink(name, a.Err)
				break
			}
		}
	}
	probed := map[string]Rex{}
	failed := map[string]error{}
	for _, m := range s.active() {
		if m.Team != s.members[a.Pane].Team {
			continue
		}
		r, ok := probed[m.Host]
		if !ok {
			r, failed[m.Host] = a.at(m.Host)
			probed[m.Host] = r
		}
		var state string
		var front Agent
		err := failed[m.Host]
		var frontErr error
		if err == nil {
			state, err = r.State(m.Pane)
			if !transportError(err) {
				front, frontErr = r.Caller(m.Pane, true)
			}
		}
		switch {
		case m.Host != "" && (transportError(err) || transportError(frontErr)):
			state = "host not reachable"
			failed[m.Host] = errors.Join(err, frontErr)
		case errors.Is(err, errHostChanged):
			state = err.Error()
		case errors.Is(frontErr, errNoAgent):
			state = "no agent"
		case err != nil || frontErr != nil:
			state = "unknown"
		case state == "error":
			state = "error, needs a person"
		case (state == "idle" || state == "done") && !m.inFront(front):
			state = "agent changed"
		case m.Cues >= cueLimit && state != "blocked" && state != "working":
			state = "not answering"
		}
		c := s.counts(m, false)
		address := m.Pane
		if m.Host != "" {
			address += " " + m.Host
		}
		if _, err := fmt.Fprintf(a.Out, "%s %s  %s  %d new  %d overdue\n", m.Name, address, state, c.New, c.Overdue); err != nil {
			return err
		}
	}
	return nil
}
