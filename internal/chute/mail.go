package chute

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type sendOptions struct {
	Target, Body, Reply, Resend, ID string
	Ask                             bool
	By                              time.Duration
}

func (o *sendOptions) parse(fs *flag.FlagSet, args []string) error {
	fs.StringVar(&o.ID, "retry", "", "reuse an uncertain send ID with the original arguments")
	fs.StringVar(&o.Target, "to", "", "agent name or Rex block ID")
	fs.StringVar(&o.Reply, "reply-to", "", "message ID to answer")
	fs.StringVar(&o.Resend, "resend", "", "sent message ID to repeat to its original pane")
	fs.StringVar(&o.Body, "body", "", "message text")
	path := fs.String("body-file", "", "file containing the message text")
	fs.BoolVar(&o.Ask, "ask", false, "request a reply")
	fs.Func("reply-by", "request a reply within this duration, e.g. 30m", func(value string) error {
		by, err := time.ParseDuration(value)
		if err != nil || by <= 0 || by >= retention {
			return fmt.Errorf("reply-by must be positive and less than 7 days")
		}
		o.By = by
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected send argument %q", fs.Arg(0))
	}
	if o.ID != "" && !mailID.MatchString(o.ID) {
		return fmt.Errorf("invalid retry ID")
	}
	if o.Resend != "" {
		n := fs.NFlag()
		if o.ID != "" {
			n--
		}
		if n != 1 {
			return fmt.Errorf("use --resend by itself")
		}
		return nil
	}
	if (o.Target == "") == (o.Reply == "") {
		return fmt.Errorf("choose one of --to, --reply-to or --resend")
	}
	if (*path == "") == (o.Body == "") {
		return fmt.Errorf("choose one of --body or --body-file")
	}
	if *path != "" {
		data, err := os.ReadFile(*path)
		if err != nil {
			return err
		}
		o.Body = string(data)
	}
	if o.Body == "" {
		return fmt.Errorf("empty message")
	}
	return nil
}

func (s *store) find(id string) *message {
	for _, m := range s.mail {
		if m.ID == id {
			return m
		}
	}
	return nil
}

func (s *store) destination(me *member, o sendOptions) (*member, error) {
	switch {
	case o.Resend != "":
		old := s.find(o.Resend)
		if old == nil || old.From != me.Address {
			return nil, fmt.Errorf("unknown sent message %q", o.Resend)
		}
		return s.exact(old.To)
	case o.Reply != "":
		old := s.find(o.Reply)
		if old == nil || old.To != me.Address {
			return nil, fmt.Errorf("unknown received message %q", o.Reply)
		}
		return s.exact(old.From)
	default:
		return s.resolve(me, o.Target)
	}
}

func newID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func (o sendOptions) fingerprint() string {
	b, _ := json.Marshal(o)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// A retry must work even when the original name has moved or gone.
func (s *store) receipt(me *member, o sendOptions) (string, error) {
	if o.ID != "" {
		if old := s.find(o.ID); old != nil {
			if old.From != me.Address || old.Fingerprint != o.fingerprint() {
				return "", fmt.Errorf("message ID already used for another request")
			}
			return old.Receipt, nil
		}
	}
	return "", nil
}

// destination already checked the sender and any referenced message in this snapshot.
func (s *store) send(me, dst *member, o sendOptions, receipt string) (*message, error) {
	fingerprint := ""
	if o.ID != "" {
		fingerprint = o.fingerprint()
	} else {
		o.ID = newID()
	}
	var original, answers string
	if o.Resend != "" {
		old := s.find(o.Resend)
		if s.unanswered(old) {
			original = old.key().id
		}
		o.Body, o.Ask, o.Reply = old.Body, old.Ask, old.ReplyTo
		answers = old.Answers
		if !old.ReplyBy.IsZero() {
			o.By = old.ReplyBy.Sub(old.Sent)
		}
	} else if o.Reply != "" {
		if old := s.find(o.Reply); old.Ask {
			answers = old.key().id
		}
	}
	m := message{ID: o.ID, Fingerprint: fingerprint, Receipt: receipt, From: me.Address, Name: me.Name, To: dst.Address,
		Sent: s.now, Body: o.Body, Ask: o.Ask, ReplyTo: o.Reply, Original: original, ResendOf: o.Resend, Answers: answers,
		ResetCue: dst.cueID()}
	if o.By > 0 {
		m.Ask = true
		m.ReplyBy = s.now.Add(o.By)
	}
	if err := m.save(); err != nil {
		return nil, err
	}
	if dst.Cues != 0 {
		dst.resetCues()
		if err := dst.save(); err != nil {
			fmt.Fprintf(s.warn, "sent, cue reset failed: %v\n", err)
		}
	}
	return &m, nil
}

// A reply to any repeat answers the same ask between the same two addresses.
type askKey struct {
	from, to Address
	id       string
}

func (m *message) key() askKey {
	id := m.Original
	if id == "" {
		id = m.ID
	}
	return askKey{m.From, m.To, id}
}

func (s *store) unanswered(m *message) bool { return m.Ask && !s.answered[m.key()] }
func (s *store) overdue(m *message) bool {
	return s.unanswered(m) && !m.ReplyBy.IsZero() && !m.ReplyBy.After(s.now)
}

func (s *store) summary(me Address, out io.Writer) error {
	var waiting, late []string
	for _, m := range s.mail {
		if m.To == me && m.Shown && s.unanswered(m) {
			waiting = append(waiting, m.ID)
		}
		if m.From == me && s.overdue(m) {
			late = append(late, m.ID+" ("+m.To.Pane+")")
		}
	}
	if len(waiting) > 0 {
		if _, err := fmt.Fprintln(out, "Unanswered asks:", strings.Join(waiting, ", ")); err != nil {
			return err
		}
	}
	if len(late) > 0 {
		if _, err := fmt.Fprintln(out, "Overdue replies:", strings.Join(late, ", ")); err != nil {
			return err
		}
	}
	return nil
}

func renderMail(m *message) string {
	info := ""
	if m.Ask {
		info = " [ask]"
	}
	if !m.ReplyBy.IsZero() {
		info += " due " + m.ReplyBy.Local().Format("2006-01-02 15:04:05 MST")
	}
	if m.ResendOf != "" {
		info += " resend of " + m.ResendOf
	} else if m.Original != "" {
		info += " resend of " + m.Original
	}
	if m.ReplyTo != "" {
		info += " reply to " + m.ReplyTo
	}
	body := strings.Map(func(r rune) rune {
		if r == '\u2028' || r == '\u2029' {
			return '\n'
		}
		if unicode.Is(unicode.Bidi_Control, r) || (unicode.IsControl(r) && r != '\n' && r != '\t') {
			return -1
		}
		return r
	}, strings.TrimSuffix(m.Body, "\n"))
	return fmt.Sprintf("%s from %s (%s)%s\n│ %s\n", m.ID, m.Name, m.From.Pane, info, strings.ReplaceAll(body, "\n", "\n│ "))
}

// A reminder or cleanup can happen while the reader is printing.
func (s *store) markShown(m *message) error {
	return locked(s.home, func() error {
		if err := checkTeam(filepath.Join(m.To.Team, folder)); err != nil {
			return err
		}
		if err := checkTeamDir(m.To.inbox()); err != nil {
			return err
		}
		var current message
		if err := load(filepath.Join(m.To.inbox(), m.ID), &current); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		if current.ID != m.ID || current.To != m.To || current.From != m.From {
			return fmt.Errorf("message %s changed", m.ID)
		}
		if current.Revision != m.Revision {
			return nil // A nudge marked it new while check was printing.
		}
		current.Shown = true
		return current.save()
	})
}

func (s *store) check(me *member, id string, out io.Writer, confirm func() error) error {
	var offered []message
	// Fit a batch in a tool response, but never starve a large first item.
	const budget = 12 * 1024
	used, more := 0, 0
	for _, m := range s.mail {
		if m.To != me.Address || (id == "" && m.Shown) || (id != "" && id != m.ID) {
			continue
		}
		text := renderMail(m)
		if more > 0 || (used > 0 && used+len(text) > budget) {
			more++
			continue
		}
		n, err := io.WriteString(out, text)
		if err != nil {
			return err
		}
		if n != len(text) {
			return io.ErrShortWrite
		}
		used += n
		if !m.Shown {
			if confirm != nil {
				offered = append(offered, *m)
			} else if err := s.markShown(m); err != nil {
				return err
			}
			m.Shown = true
		}
	}
	if more > 0 {
		if _, err := fmt.Fprintf(out, "%d more new, run check again.\n", more); err != nil {
			return err
		}
	}
	if id != "" && used == 0 {
		return fmt.Errorf("unknown received message %q", id)
	}
	if used == 0 {
		if _, err := fmt.Fprintln(out, "No new mail."); err != nil {
			return err
		}
	}
	if err := s.summary(me.Address, out); err != nil || confirm == nil {
		return err
	}
	if err := confirm(); err != nil {
		return err
	}
	// The client wrote the complete offer. Never consume a later nudge or
	// mark mail after the pane has changed hands.
	return locked(s.home, func() error {
		var p pointer
		if err := load(s.pointerPath(me.Pane), &p); err != nil {
			return err
		}
		if p != s.pointers[me.Pane] {
			return fmt.Errorf("membership changed during check")
		}
		if err := checkTeam(filepath.Join(me.Team, folder)); err != nil {
			return err
		}
		if err := checkTeamDir(me.inbox()); err != nil {
			return err
		}
		for _, m := range offered {
			var current message
			if err := load(filepath.Join(me.inbox(), m.ID), &current); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return err
			}
			if current == m {
				current.Shown = true
				if err := current.save(); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Printing is outside the store lock. Reset only the count we actually saw,
// without overwriting a concurrent rename, restart or newer cue.
func (s *store) resetAfterCheck(me *member) error {
	return locked(s.home, func() error {
		var p pointer
		if err := load(s.pointerPath(me.Pane), &p); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		if !p.active() || p.Team != me.Team {
			return nil
		}
		if err := checkTeam(filepath.Join(me.Team, folder)); err != nil {
			return err
		}
		current := member{Address: me.Address}
		if err := load(me.memberPath(), &current); err != nil {
			return err
		}
		if current.Cues != 0 && current.cueID() == me.cueID() {
			current.resetCues()
			return current.save()
		}
		return nil
	})
}

func (s *store) nudge(me, dst *member, out io.Writer) error {
	pane := dst.Pane
	n := 0
	changed := false
	for _, m := range s.mail {
		if m.From != me.Address || m.To.Pane != pane || !s.unanswered(m) {
			continue
		}
		if m.To != dst.Address {
			changed = true
			continue
		}
		m.Shown = false
		m.Revision = rand.Text()
		m.ResetCue = dst.cueID()
		if err := m.save(); err != nil {
			return err
		}
		n++
	}
	if n == 0 && changed {
		return fmt.Errorf("pane changed teams: %s", pane)
	}
	if n > 0 {
		dst.resetCues()
		if err := dst.save(); err != nil {
			return err
		}
	}
	noun := "asks"
	if n == 1 {
		noun = "ask"
	}
	_, err := fmt.Fprintf(out, "%d unanswered %s marked new for %s\n", n, noun, pane)
	return err
}
