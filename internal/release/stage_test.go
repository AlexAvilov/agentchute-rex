package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const tag = "v0.1.3"

var file = "agentchute-rex_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"

// says is a program that answers as the release does.
func says(text string) string { return "#!/bin/sh\n[ \"$*\" = version ] && " + text + "\n" }

var good = says("echo agentchute-rex " + tag)

type entry struct {
	name, body string
	kind       byte // a plain file when 0
	link       string
}

func packed(t *testing.T, entries ...entry) string {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	w := tar.NewWriter(z)
	for _, e := range entries {
		if e.kind == 0 {
			e.kind = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Linkname: e.link, Size: int64(len(e.body)), Mode: 0o755}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func sum(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }

// place is an installed program with a neighbour, and the check that both are untouched.
func place(t *testing.T) (target string, untouched func()) {
	t.Helper()
	dir := t.TempDir()
	target = filepath.Join(dir, "agentchute-rex")
	other := filepath.Join(dir, ".agentchute-rex.Ab12Cd34") // as install.sh names its own
	for _, name := range []string{target, other} {
		if err := os.WriteFile(name, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	return target, func() {
		t.Helper()
		now, err := os.Lstat(target)
		if err != nil || !os.SameFile(before, now) || now.Mode() != before.Mode() || !now.ModTime().Equal(before.ModTime()) {
			t.Errorf("the installed program was touched: %v, %v", now, err)
		}
		if data, _ := os.ReadFile(target); string(data) != "old" {
			t.Errorf("the installed program now holds %q", data)
		}
		if names := list(t, dir); len(names) != 2 {
			t.Errorf("the folder now holds %q", names)
		}
	}
}

func list(t *testing.T, dir string) (names []string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		names = append(names, f.Name())
	}
	return names
}

func assets(list, archive string) map[string]func(*http.Request) *http.Response {
	return map[string]func(*http.Request) *http.Response{
		releases + "download/" + tag + "/checksums.txt": reply(http.StatusOK, list),
		releases + "download/" + tag + "/" + file:       reply(http.StatusOK, archive),
	}
}

func TestUpdateStage(t *testing.T) {
	archive := packed(t, entry{name: "agentchute-rex", body: good}, entry{name: "LICENSE", body: "MIT"}, entry{name: "README.md", body: "Read"})
	list := sum("other") + "  agentchute-rex_plan9_mips.tar.gz\n" + sum(archive) + "  " + file + "\n"
	for _, c := range []struct{ had, want os.FileMode }{{0o755, 0o755}, {0o775, 0o755}, {0o777, 0o755}, {0o700, 0o700}, {0o4775, 0o755}} {
		target, untouched := place(t)
		s, f := source(t, assets(list, archive))
		// The repository has moved, but the files still come from the fixed address.
		got, err := s.Stage(t.Context(), Release{tag, "agentchute", "rex-mail"}, target, c.had)
		if err != nil {
			t.Fatal(err)
		}
		now, err := os.Lstat(got.Path)
		if err != nil || !os.SameFile(now, got.Info) || now.Mode() != c.want || filepath.Dir(got.Path) != filepath.Dir(target) {
			t.Errorf("staged %s as %v, %v", got.Path, now.Mode(), err)
		}
		if data, _ := os.ReadFile(got.Path); string(data) != good {
			t.Errorf("staged %q", data)
		}
		if strings.Join(f.asked, "\n") != "GET "+releases+"download/"+tag+"/checksums.txt\nGET "+releases+"download/"+tag+"/"+file {
			t.Errorf("asked %q", f.asked)
		}
		os.Remove(got.Path)
		untouched()
	}
}

func TestUpdateStageRefused(t *testing.T) {
	program := entry{name: "agentchute-rex", body: good}
	whole := packed(t, program, entry{name: "LICENSE", body: "MIT"})
	line := func(archive string) string { return sum(archive) + "  " + file + "\n" }
	small := production
	small.checksums, small.archive, small.unpacked, small.program = 1000, 5000, 20000, 9000
	zeros := strings.Repeat("\x00", 30000)
	for _, c := range []struct {
		name, list, archive, say string
	}{
		{"wrong checksum", line("another"), whole, "does not match its checksum"},
		{"program not listed", sum(whole) + "  other.tar.gz\n", whole, "is not listed"},
		{"a longer name listed", sum(whole) + "  x" + file + "\n" + sum(whole) + "  dist/" + file + "\n", whole, "is not listed"},
		{"listed twice", line(whole) + line(whole), whole, "is listed twice"},
		{"listed twice, once for binary mode", line(whole) + sum(whole) + " *" + file + "\n", whole, "is listed twice"},
		{"short checksum", sum(whole)[:62] + "  " + file + "\n", whole, "is damaged"},
		{"long checksum", sum(whole) + "00  " + file + "\n", whole, "is damaged"},
		{"checksum with other letters", strings.Repeat("zz", 32) + "  " + file + "\n", whole, "is damaged"},
		{"empty list", "", whole, "is not listed"},
		{"endless list", line(whole) + strings.Repeat("x", 1000), whole, "checksums.txt of v0.1.3 is larger"},
		{"endless archive", line(whole), strings.Repeat("x", 5001), file + " of v0.1.3 is larger"},
		{"no program", "", packed(t, entry{name: "LICENSE", body: "MIT"}), "holds no agentchute-rex"},
		{"empty archive", "", packed(t), "holds no agentchute-rex"},
		{"program twice", "", packed(t, program, entry{name: "LICENSE"}, program), "twice"},
		{"program in a folder", "", packed(t, entry{name: "bin/agentchute-rex", body: good}), "not the plain file"},
		{"program here and in a folder", "", packed(t, program, entry{name: "bin/agentchute-rex", body: good}), "not the plain file"},
		{"program with a dot folder", "", packed(t, entry{name: "./agentchute-rex", body: good}), "not the plain file"},
		{"program above the folder", "", packed(t, entry{name: "../agentchute-rex", body: good}), "not the plain file"},
		{"program at the root of the disk", "", packed(t, entry{name: "/agentchute-rex", body: good}), "not the plain file"},
		{"program is a link", "", packed(t, entry{name: "agentchute-rex", kind: tar.TypeSymlink, link: "/bin/sh"}), "not the plain file"},
		{"program is a second name", "", packed(t, entry{name: "LICENSE", body: "x"}, entry{name: "agentchute-rex", kind: tar.TypeLink, link: "LICENSE"}), "not the plain file"},
		{"program is a folder", "", packed(t, entry{name: "agentchute-rex/", kind: tar.TypeDir}), "not the plain file"},
		{"program is a pipe", "", packed(t, entry{name: "agentchute-rex", kind: tar.TypeFifo}), "not the plain file"},
		{"program too big", "", packed(t, entry{name: "agentchute-rex", body: zeros[:9001]}), "agentchute-rex is larger"},
		{"too much beside it, before", "", packed(t, entry{name: "README.md", body: zeros}, program), "larger than"},
		{"too much beside it, after", "", packed(t, program, entry{name: "README.md", body: zeros}), "larger than"},
		{"too much after the last file", "", whole + gz(t, zeros), "larger than"},
		{"not packed", "", good, "invalid header"},
		{"cut short", "", whole[:len(whole)-9], "unexpected EOF"},
		{"cut short inside the program", "", whole[:60], "unexpected EOF"},
		{"damaged end", "", whole[:len(whole)-8] + "\x00\x00\x00\x00" + whole[len(whole)-4:], "invalid checksum"},
		{"something behind the archive", "", whole + "something more", "invalid header"},
		{"not a list of files", "", gz(t, strings.Repeat("x", 2000)), "invalid tar header"},
		{"another version", "", packed(t, entry{name: "agentchute-rex", body: says("echo agentchute-rex v0.1.2")}), `calls itself "agentchute-rex v0.1.2\n"`},
		{"more than the version", "", packed(t, entry{name: "agentchute-rex", body: says("echo agentchute-rex v0.1.3; echo hello")}), "calls itself"},
		{"no end of line", "", packed(t, entry{name: "agentchute-rex", body: says("printf %s 'agentchute-rex v0.1.3'")}), "calls itself"},
		{"right version, then a failure", "", packed(t, entry{name: "agentchute-rex", body: says("echo agentchute-rex v0.1.3; exit 1")}), "does not run: exit status 1"},
		{"talks without end", "", packed(t, entry{name: "agentchute-rex", body: says("while :; do echo agentchute-rex v0.1.3; done")}), "does not run"},
		{"for another system", "", packed(t, entry{name: "agentchute-rex", body: "\x7fNOT a program"}), "does not run"},
	} {
		t.Run(c.name, func(t *testing.T) {
			target, untouched := place(t)
			if c.list == "" && c.name != "empty list" {
				c.list = line(c.archive)
			}
			for _, length := range []string{"known", "unknown"} {
				answers := assets(c.list, c.archive)
				if length == "unknown" {
					for at, answer := range answers {
						answers[at] = func(r *http.Request) *http.Response {
							res := answer(r)
							res.ContentLength = -1
							return res
						}
					}
				}
				s, _ := source(t, answers)
				s.limits = small
				got, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755)
				if err == nil || got != (Staged{}) || !strings.Contains(err.Error(), c.say) {
					t.Errorf("length %s: got %+v, %v", length, got, err)
				}
				if errors.Is(err, ErrUnreachable) {
					t.Errorf("a refused file counts as no answer: %v", err)
				}
				untouched()
			}
		})
	}
}

func gz(t *testing.T, data string) string {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	io.WriteString(z, data)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// Every limit holds exactly: the last byte allowed passes.
func TestUpdateStageLimits(t *testing.T) {
	archive := packed(t, entry{name: "agentchute-rex", body: good})
	list := sum(archive) + " *" + file + "\n"
	plain, err := gzip.NewReader(strings.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	unpacked, err := io.Copy(io.Discard, plain)
	if err != nil {
		t.Fatal(err)
	}
	exact := production
	exact.checksums, exact.archive, exact.unpacked, exact.program = int64(len(list)), int64(len(archive)), unpacked, int64(len(good))
	for name, lower := range map[string]func(*limits){
		"": func(*limits) {}, "checksums": func(l *limits) { l.checksums-- }, "archive": func(l *limits) { l.archive-- },
		"unpacked": func(l *limits) { l.unpacked-- }, "program": func(l *limits) { l.program-- },
	} {
		target, untouched := place(t)
		s, _ := source(t, assets(list, archive))
		s.limits = exact
		lower(&s.limits)
		got, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755)
		if name == "" {
			if err != nil {
				t.Errorf("exact limits: %v", err)
			}
			os.Remove(got.Path)
		} else if !errors.Is(err, errLarge) {
			t.Errorf("one byte less for %s: %v", name, err)
		}
		untouched()
	}
}

func TestUpdateStageNoFile(t *testing.T) {
	target, untouched := place(t)
	list := releases + "download/" + tag + "/checksums.txt"
	for _, c := range []struct {
		answer func(*http.Request) *http.Response
		say    string
	}{
		{reply(http.StatusNotFound, "no"), "404 Not Found"},
		{reply(http.StatusPartialContent, "part"), "206 Partial Content"},
		{to("https://example.com/list"), install},
		{to(list), "too many redirects"},
	} {
		s, f := source(t, map[string]func(*http.Request) *http.Response{list: c.answer})
		_, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755)
		if err == nil || !strings.Contains(err.Error(), c.say) || errors.Is(err, ErrUnreachable) {
			t.Errorf("want %q, got %v", c.say, err)
		}
		if len(f.asked) > production.redirects+1 {
			t.Errorf("%d questions", len(f.asked))
		}
		untouched()
	}
	s, f := source(t, nil)
	for _, r := range []struct{ tag, target string }{{"v0.1.3/../../x", target}, {"", target}, {tag, "agentchute-rex"}} {
		if _, err := s.Stage(t.Context(), Release{Tag: r.tag}, r.target, 0o755); err == nil || len(f.asked) != 0 {
			t.Errorf("staged %q beside %q: %v, asked %q", r.tag, r.target, err, f.asked)
		}
	}
	untouched()
}

// trickle sends part after part with a pause before each, and stops with the request.
type trickle struct {
	ctx   context.Context
	parts []string
	pause time.Duration
}

func (b *trickle) Read(p []byte) (int, error) {
	pause := b.pause
	if len(b.parts) == 0 {
		return 0, io.EOF
	}
	if b.parts[0] == "" {
		pause = time.Hour
	}
	select {
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	case <-time.After(pause):
	}
	n := copy(p, b.parts[0])
	b.parts = b.parts[1:]
	return n, nil
}

func (b *trickle) Close() error { return nil }

func TestUpdateStageSlow(t *testing.T) {
	archive := packed(t, entry{name: "agentchute-rex", body: good})
	slow := func(pause time.Duration, parts ...string) func(*http.Request) *http.Response {
		return func(r *http.Request) *http.Response {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: -1, Body: &trickle{r.Context(), parts, pause}}
		}
	}
	var bytes []string
	for i := 0; i < len(archive); i += 8 {
		bytes = append(bytes, archive[i:min(i+8, len(archive))])
	}
	at := releases + "download/" + tag + "/" + file
	for _, c := range []struct {
		name   string
		answer func(*http.Request) *http.Response
		quiet  time.Duration
		whole  time.Duration
		say    string
	}{
		// Slower in all than the quiet limit, but never quiet for that long.
		{"slow but steady", slow(50*time.Millisecond, bytes...), 400 * time.Millisecond, time.Minute, ""},
		{"stops in the middle", slow(0, archive[:20], ""), 100 * time.Millisecond, time.Minute, "nothing arrived for 100ms"},
		{"never begins", func(r *http.Request) *http.Response { <-r.Context().Done(); return nil }, 100 * time.Millisecond, time.Minute, "nothing arrived for 100ms"},
		{"too slow in all", slow(50*time.Millisecond, bytes...), time.Minute, 200 * time.Millisecond, "took longer than 200ms"},
		{"connection lost", func(*http.Request) *http.Response {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: 1000, Body: io.NopCloser(io.MultiReader(strings.NewReader("part"), broken{}))}
		}, time.Minute, time.Minute, "connection reset"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.say == "" && time.Duration(len(bytes))*50*time.Millisecond <= c.quiet {
				t.Fatalf("only %d parts", len(bytes))
			}
			target, untouched := place(t)
			answers := assets(sum(archive)+"  "+file+"\n", archive)
			answers[at] = c.answer
			s, _ := source(t, answers)
			s.limits.quiet, s.limits.stage = c.quiet, c.whole
			got, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755)
			if c.say == "" {
				if err != nil {
					t.Error(err)
				}
				os.Remove(got.Path)
			} else if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), c.say) {
				t.Errorf("got %v", err)
			}
			untouched()
		})
	}
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, syscall.ECONNRESET }

func TestUpdateStageStopped(t *testing.T) {
	// The person presses Ctrl-C while the new program is asked for its version.
	mark := filepath.Join(t.TempDir(), "started")
	archive := packed(t, entry{name: "agentchute-rex", body: says("{ : > '" + mark + "'; exec sleep 60; }")})
	target, untouched := place(t)
	s, _ := source(t, assets(sum(archive)+"  "+file+"\n", archive))
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(mark); err == nil {
				cancel(errors.New("interrupt signal received"))
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if _, err := s.Stage(ctx, Release{Tag: tag}, target, 0o755); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnreachable) {
		t.Errorf("got %v", err)
	}
	untouched()

	// And one that does not answer.
	s, _ = source(t, assets(sum(archive)+"  "+file+"\n", archive))
	s.limits.run = 200 * time.Millisecond
	if _, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755); err == nil || !strings.Contains(err.Error(), "does not run: no answer within 200ms") {
		t.Errorf("got %v", err)
	}
	untouched()
}

func TestUpdateStageLeftovers(t *testing.T) {
	archive := packed(t, entry{name: "agentchute-rex", body: good})
	target, untouched := place(t)
	dir := filepath.Dir(target)
	at := func(name string) string { return filepath.Join(dir, name) }
	for _, name := range []string{"12345", "0"} {
		if err := os.WriteFile(at(leftoverPrefix+name), []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Names that only look alike, and things that are no plain files, stay.
	keep := []string{leftoverPrefix + "1a", leftoverPrefix, "x" + leftoverPrefix + "1", leftoverPrefix + "7", leftoverPrefix + "8"}
	for _, name := range keep[:3] {
		if err := os.WriteFile(at(name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Symlink(target, at(keep[3])), os.Mkdir(at(keep[4]), 0o700)); err != nil {
		t.Fatal(err)
	}
	s, _ := source(t, assets(sum(archive)+"  "+file+"\n", archive))
	got, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(got.Path)
	if names := list(t, dir); len(names) != 2+len(keep) {
		t.Errorf("the folder now holds %q", names)
	}
	for _, name := range keep {
		if err := os.Remove(at(name)); err != nil {
			t.Error(err)
		}
	}
	untouched()
}

// The installed program is no leftover, whatever its name and however target spells it.
func TestUpdateStageOddName(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	odd, old, link := at(leftoverPrefix+"12345"), at(leftoverPrefix+"678"), at("agentchute-rex")
	if err := errors.Join(os.WriteFile(odd, []byte("old"), 0o755), os.Symlink(odd, link)); err != nil {
		t.Fatal(err)
	}
	s := Source{refusing{}, production}
	targets := []string{odd, link}
	if other := at(strings.ToUpper(leftoverPrefix + "12345")); sameFile(odd, other) { // a disk that ignores capitals
		targets = append(targets, other)
	}
	for _, target := range targets {
		if err := os.WriteFile(old, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755); !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: %v", target, err)
		}
		if data, err := os.ReadFile(odd); err != nil || string(data) != "old" {
			t.Fatalf("with %s the installed program is %q, %v", target, data, err)
		}
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			t.Errorf("with %s the file that is left over stays: %v", target, err)
		}
	}
	// A target that is not there protects nothing, so nothing is removed.
	if _, err := s.Stage(t.Context(), Release{Tag: tag}, at("gone"), 0o755); err == nil {
		t.Error("no error")
	}
	if _, err := os.Lstat(odd); err != nil {
		t.Error(err)
	}
}

func sameFile(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// refusing is a network that is not there.
type refusing struct{}

func (refusing) RoundTrip(*http.Request) (*http.Response, error) { return nil, syscall.ECONNREFUSED }

func TestUpdateStageFolder(t *testing.T) {
	archive := packed(t, entry{name: "agentchute-rex", body: good})
	target, untouched := place(t)
	dir := filepath.Dir(target)
	// The group may write here, as in many Linux homes. That is no reason to refuse.
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	s, _ := source(t, assets(sum(archive)+"  "+file+"\n", archive))
	got, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o777)
	if err != nil {
		t.Fatal(err)
	}
	if got.Info.Mode() != 0o755 {
		t.Errorf("staged with mode %v", got.Info.Mode())
	}
	os.Remove(got.Path)
	if os.Geteuid() != 0 {
		os.Chmod(dir, 0o555)
		s, _ = source(t, assets(sum(archive)+"  "+file+"\n", archive))
		if _, err := s.Stage(t.Context(), Release{Tag: tag}, target, 0o755); !errors.Is(err, os.ErrPermission) {
			t.Errorf("staged in a folder that cannot be written: %v", err)
		}
		os.Chmod(dir, 0o755)
	}
	untouched()
}
