package chute

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *fixture) send(from, to, body string, options ...string) string {
	f.t.Helper()
	out := f.run(from, append([]string{"send", "--to", to, "--body", body}, options...)...)
	fields := strings.Fields(out)
	if len(fields) < 4 || !mailID.MatchString(fields[1]) {
		f.t.Fatal(out)
	}
	return fields[1]
}

func TestReadReplyAndReread(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	id := f.send(a, b, "a task\n\x1b[2Jspoof", "--ask")
	f.fail(c, "unknown", "check", id)
	f.fail(c, "unknown", "send", "--reply-to", id, "--body", "wrong")
	f.fail(b, "flag provided but not defined", "check", "--pending")
	first := f.run(b, "check")
	contains(t, first, id, a, "[ask]", "│ a task\n│ [2Jspoof", "Unanswered asks: "+id)
	if got := f.run(b, "check"); strings.Contains(got, "a task") || !strings.Contains(got, id) {
		t.Fatal(got)
	}
	contains(t, f.run(b, "check", id), "a task")
	f.run(a, "join", "newname")
	f.run(c, "join", "codex")
	f.fail(b, "choose one", "send", "--reply-to", id, "--to", "codex", "--body", "misrouted")
	contains(t, f.run(b, "send", "--reply-to", id, "--body", "ok"), "newname", a)
	if got := f.run(b, "check"); strings.Contains(got, id) {
		t.Fatal(got)
	}
	contains(t, f.run(a, "check"), "reply to "+id, "│ ok")
	contains(t, f.run(c, "check"), "No new mail")
	contains(t, f.run(b, "check", id), "a task")
}

func TestAnswerToResendClosesOriginal(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	original := f.send(a, b, "first", "--reply-by", "1m")
	other := f.send(a, b, "second", "--ask")
	f.now = f.now.Add(time.Minute)
	copyID := strings.Fields(f.run(a, "send", "--resend", original))[1]
	repeat := strings.Fields(f.run(a, "send", "--resend", copyID))[1]
	f.run(b, "check")
	f.run(b, "send", "--reply-to", repeat, "--body", "answer")
	contains(t, f.run(a, "who"), "0 overdue")
	if got := f.run(b, "check"); strings.Contains(got, original) || strings.Contains(got, copyID) || !strings.Contains(got, other) {
		t.Fatal(got)
	}
	contains(t, f.run(a, "nudge", b), "1 unanswered")
}

func TestMailBidiControls(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "ab\u202ecd\u202c\u2066ef\u2069\u200f\u061c שלום")
	contains(t, f.run(b, "check"), "abcdef שלום")
}

func TestInvalidMailIsQuietAndExpires(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	id := f.send(a, b, "original")
	dir := filepath.Join(f.team, folder, "mail")
	for _, data := range []string{"{", read(t, filepath.Join(dir, b, id))} {
		path := filepath.Join(dir, a, id)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, f.now, f.now); err != nil {
			t.Fatal(err)
		}
		var out, warnings bytes.Buffer
		app := f.app(a, &out)
		app.Err = &warnings
		if err := app.Run("check"); err != nil || warnings.Len() != 0 || out.String() != "No new mail.\n" {
			t.Fatal(err, warnings.String(), out.String())
		}
		f.scan("[]")
		read(t, path)
		old := f.now.Add(-retention)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		f.scan("[]")
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("kept invalid file", err)
		}
	}
	contains(t, f.run(b, "check"), "original")
}

func TestStalledReaderDoesNotBlockScan(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, strings.Repeat("x", 300000))
	reader, writer := io.Pipe()
	defer reader.Close()
	checked := make(chan error, 1)
	go func() {
		err := f.app(b, writer).Run("check")
		writer.CloseWithError(err)
		checked <- err
	}()
	if _, err := reader.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	scanned := make(chan error, 1)
	go func() { scanned <- f.app("", io.Discard).Run("scan") }()
	select {
	case err := <-scanned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("slow reader holds store lock")
	}
	var out bytes.Buffer
	go func() { checked <- f.app(b, &out).Run("check") }()
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-checked; err != nil {
			t.Fatal(err)
		}
	}
	if out.String() != "No new mail.\n" {
		t.Fatal("second reader saw the same mail")
	}
}

func TestNudgeDuringCheck(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "still waiting", "--ask")
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() { writer.CloseWithError(f.app(b, writer).Run("check")) }()
	// Reading just one byte holds the first write open until after the nudge.
	if _, err := reader.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	contains(t, f.run(a, "nudge", b), "1 unanswered ask marked new")
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatal(err)
	}
	contains(t, f.run(b, "check"), "│ still waiting")
	contains(t, f.run(b, "check"), "No new mail")
}

func TestNudgeOnlyOwnOpenAsks(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	f.send(a, b, "ordinary")
	closed := f.send(a, b, "answered", "--ask")
	f.send(c, b, "elsewhere", "--ask")
	open := f.send(a, b, "outstanding", "--ask")
	f.run(b, "check")
	f.run(b, "send", "--reply-to", closed, "--body", "answered")
	contains(t, f.run(a, "nudge", b), "1 unanswered")
	got := f.run(b, "check")
	contains(t, got, open, "│ outstanding")
	for _, body := range []string{"ordinary", "answered", "elsewhere"} {
		if strings.Contains(got, "│ "+body) {
			t.Fatal(got)
		}
	}
}

func TestFollowupsStayWithRenamedPane(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	id := f.send(a, "codex-2", "pinned", "--ask")
	f.run(b, "check")
	f.run(b, "join", "reviewer")
	f.run(c, "join", "codex-2")
	contains(t, f.run(a, "nudge", b), "1 unanswered")
	contains(t, f.run(b, "check"), "pinned")
	contains(t, f.run(a, "send", "--resend", id), "reviewer", b)
	contains(t, f.run(b, "check"), "pinned")
	contains(t, f.run(c, "check"), "No new mail")
}

func TestReplyToAnotherTeam(t *testing.T) {
	f := newFixture(t)
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.app("", io.Discard).setup(other); err != nil {
		t.Fatal(err)
	}
	f.r.agents[b] = Agent{Program: "grok", Dir: other}
	f.join(a, b, c)
	f.fail(a, "no joined", "send", "--to", "grok", "--body", "x")
	id := f.send(a, b, "cross-team", "--reply-by", "20s")
	contains(t, f.run(b, "check"), "cross-team")
	f.run(b, "send", "--reply-to", id, "--body", "back")
	contains(t, f.run(a, "check"), "back")
	follow := f.send(a, b, "follow", "--ask")
	reverse := f.send(b, a, "reverse", "--ask")
	contains(t, f.run(a, "send", "--resend", follow), b)
	f.run(b, "leave")
	f.r.agents[b] = Agent{Program: "grok", Dir: f.team}
	f.run(b, "join", "grok")
	f.fail(a, "changed teams", "send", "--reply-to", reverse, "--body", "no")
	f.fail(a, "changed teams", "nudge", b)
	f.fail(a, "changed teams", "send", "--resend", follow)
	contains(t, f.run(b, "check"), "No new mail")
}

func TestGonePaneRefusesFollowups(t *testing.T) {
	f := newFixture(t)
	f.join(a, b, c)
	id := f.send(a, b, "example", "--ask")
	reverse := f.send(b, a, "reverse")
	delete(f.r.windows, b)
	f.scan("[]")
	contains(t, f.run(a, "send", "--resend", id), b)
	contains(t, f.run(a, "nudge", b), "2 unanswered")
	contains(t, f.run(a, "send", "--reply-to", reverse, "--body", "during move"), b)
	contains(t, f.run(b, "check"), "example", "during move")
	f.now = f.now.Add(5 * time.Second)
	f.scan(`[{"pane":"block:a","new":1,"overdue":0,"cues":0}]`)
	f.fail(a, "gone", "send", "--resend", id)
	f.fail(a, "gone", "nudge", b)
	f.fail(a, "gone", "send", "--reply-to", reverse, "--body", "no")
	if got := f.run(c, "check"); got != "No new mail.\n" {
		t.Fatal(got)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write(p []byte) (int, error) { return 1, io.ErrShortWrite }

func TestOnlyPrintedMailIsShown(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.send(a, b, "first")
	if err := f.app(b, brokenWriter{}).Run("check"); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	contains(t, f.run(b, "check"), "first")
	for i := 0; i < 3; i++ {
		f.send(a, b, fmt.Sprintf("%d %s", i, strings.Repeat("x", 13000)))
		f.now = f.now.Add(time.Second)
	}
	for i := 0; i < 3; i++ {
		got := f.run(b, "check")
		contains(t, got, fmt.Sprintf("│ %d ", i))
		if i < 2 {
			contains(t, got, fmt.Sprintf("%d more new", 2-i))
		}
	}
	contains(t, f.run(b, "check"), "No new mail")
}

func TestBodySourcesAndDeadline(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.fail(a, "reply-by", "send", "--to", b, "--body", "bad", "--reply-by", "168h")
	f.fail(a, "reply-by", "send", "--to", b, "--body", "bad", "--reply-by", "-1h")
	f.fail(a, "reply-by", "send", "--to", b, "--body", "bad", "--reply-by", "0")
	path := filepath.Join(t.TempDir(), "prose")
	if err := os.WriteFile(path, []byte("file message"), 0600); err != nil {
		t.Fatal(err)
	}
	f.run(a, "send", "--to", b, "--body-file", path)
	f.fail(a, "choose one", "send", "--to", b)
	f.fail(a, "choose one", "send", "--to", b, "--body", "both", "--body-file", path)
	contains(t, f.run(b, "check"), "file message")
}

func TestRejectDeliveryBeforeReplacementJoins(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	outgoing := f.send(a, b, "question", "--ask")
	incoming := f.send(b, a, "another", "--ask")
	f.run(a, "check")
	f.run(b, "check")
	other := t.TempDir()
	if err := f.app("", io.Discard).setup(other); err != nil {
		t.Fatal(err)
	}
	f.r.agents[b] = Agent{Program: "codex", PID: 1000008, Dir: other}
	f.r.states[b] = "working"
	f.run("", "adopt", b)
	f.fail(a, "changed teams", "send", "--reply-to", incoming, "--body", "reply")
	f.fail(a, "changed teams", "send", "--to", b, "--body", "direct")
	f.fail(a, "changed teams", "send", "--to", "codex-2", "--body", "by name")
	f.fail(a, "changed teams", "send", "--resend", outgoing)
	f.fail(a, "changed teams", "nudge", b)
	contains(t, f.run(b, "check"), "No new mail.")
	f.r.agents[b] = Agent{Program: "codex", PID: 1000009, Dir: f.team}
	contains(t, f.run(b, "check"), "No new mail.")
}

func TestAnswerSurvivesExpiryOfEarlierCopies(t *testing.T) {
	for _, which := range []string{"original", "first resend"} {
		t.Run(which, func(t *testing.T) {
			f := newFixture(t)
			f.join(a, b)
			id := f.send(a, b, "original", "--reply-by", "1m")
			f.now = f.now.Add(24 * time.Hour)
			first := strings.Fields(f.run(a, "send", "--resend", id))[1]
			f.now = f.now.Add(5 * 24 * time.Hour)
			last := strings.Fields(f.run(a, "send", "--resend", first))[1]
			f.run(b, "check")
			if which == "first resend" {
				id = first
			}
			f.run(b, "send", "--reply-to", id, "--body", "done")
			f.run(a, "check")
			f.now = f.now.Add(2 * 24 * time.Hour)
			f.scan("[]")
			for _, pane := range []string{a, b} {
				if got := f.run(pane, "check"); got != "No new mail.\n" {
					t.Fatal(got)
				}
			}
			contains(t, f.run(a, "nudge", b), "0 unanswered asks")
			contains(t, f.run(b, "check", last), "original")
		})
	}
}

func TestMailDiagnostics(t *testing.T) {
	f := newFixture(t)
	f.join(a, b)
	f.fail(a, "no other joined agent", "send", "--to", "codex", "--body", "self")
	f.fail(a, "requires a pane ID", "nudge", "codex-2")
	f.fail(a, "not joined", "send", "--to", c, "--body", "nonmember")
	var warnings bytes.Buffer
	app := f.app(a, io.Discard)
	app.Err = &warnings
	if err := app.Run("send", "--to", b, "--reply-by", "bad", "--body", "bad"); err == nil || !strings.Contains(err.Error(), "reply-by") || warnings.Len() != 0 {
		t.Fatal(err, warnings.String())
	}
	f.now = f.now.Add(1345 * time.Microsecond)
	id := f.send(a, b, "timed", "--reply-by", "30m")
	contains(t, f.run(b, "check"), "due "+f.now.Add(30*time.Minute).Local().Format("2006-01-02 15:04:05 MST"))
	contains(t, f.run(a, "nudge", b), "1 unanswered ask marked new")
	f.run(a, "send", "--resend", id)
	contains(t, f.run(b, "check"), "resend of "+id)
	plain := f.send(a, b, "note")
	f.run(a, "send", "--resend", plain)
	contains(t, f.run(b, "check"), "resend of "+plain)
}
