package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const program = "agentchute-rex"

// Staged is a checked new program beside the installed one. Who got it renames or removes it.
type Staged struct {
	Path string
	Info os.FileInfo
}

// Stage downloads the program of release r for this system, checks it, and writes it into
// the folder of target with the given mode, without write access for group and others. The
// caller holds the lock on that folder, so staged files found there are left over. The files
// always come from the fixed address, also when the repository has moved.
func (s Source) Stage(ctx context.Context, r Release, target string, mode os.FileMode) (Staged, error) {
	if !stable.MatchString(r.Tag) || !filepath.IsAbs(target) {
		return Staged{}, fmt.Errorf("cannot stage %q beside %q", r.Tag, target)
	}
	ctx, cancel := context.WithTimeoutCause(ctx, s.limits.stage, late{"the download took longer than", s.limits.stage})
	defer cancel()
	removeLeftovers(target)
	list, err := s.fetch(ctx, r.Tag, "checksums.txt", s.limits.checksums)
	if err != nil {
		return Staged{}, err
	}
	file := fmt.Sprintf("%s_%s_%s.tar.gz", program, runtime.GOOS, runtime.GOARCH)
	want, err := checksum(list, file)
	if err != nil {
		return Staged{}, fmt.Errorf("checksums.txt of %s: %w", r.Tag, err)
	}
	archive, err := s.fetch(ctx, r.Tag, file, s.limits.archive)
	if err != nil {
		return Staged{}, err
	}
	if sha256.Sum256(archive) != want {
		return Staged{}, fmt.Errorf("%s of %s does not match its checksum", file, r.Tag)
	}
	return s.write(ctx, archive, r.Tag, filepath.Dir(target), mode)
}

// write leaves the program of a checked archive in dir, or nothing.
func (s Source) write(ctx context.Context, archive []byte, tag, dir string, mode os.FileMode) (staged Staged, err error) {
	f, err := os.CreateTemp(dir, leftoverPrefix+"*") // new, and private to this user
	if err != nil {
		return Staged{}, err
	}
	defer func() {
		f.Close()
		if err != nil {
			os.Remove(f.Name())
			staged = Staged{}
		}
	}()
	if err := unpack(archive, f, s.limits); err != nil {
		return Staged{}, fmt.Errorf("the archive of %s: %w", tag, err)
	}
	if err := f.Chmod(mode.Perm() &^ 0o022); err != nil {
		return Staged{}, err
	}
	if err := f.Sync(); err != nil {
		return Staged{}, err
	}
	written, err := f.Stat()
	if err != nil {
		return Staged{}, err
	}
	// Linux does not run a file that is still open for writing.
	if err := f.Close(); err != nil {
		return Staged{}, err
	}
	now, err := os.Lstat(f.Name())
	if err != nil {
		return Staged{}, err
	}
	if !now.Mode().IsRegular() || !os.SameFile(written, now) || now.Size() != written.Size() {
		return Staged{}, fmt.Errorf("%s was changed by another program", f.Name())
	}
	if err := s.check(ctx, f.Name(), tag); err != nil {
		return Staged{}, err
	}
	return Staged{f.Name(), now}, nil
}

// check runs the new program once: it must start on this machine and be the release asked for.
func (s Source) check(ctx context.Context, file, tag string) error {
	ctx, cancel := context.WithTimeoutCause(ctx, s.limits.run, late{"no answer within", s.limits.run})
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, file, "version")
	cmd.Stdout = &atMost{&out, 1000}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if err = ended(ctx, err); err == context.Canceled {
			return err
		}
		return fmt.Errorf("the new program does not run: %w", err)
	}
	if want := program + " " + tag + "\n"; out.String() != want {
		return fmt.Errorf("the new program calls itself %q, not %q", out.String(), want)
	}
	return nil
}

// atMost fails a program that prints more than left bytes.
type atMost struct {
	to   *bytes.Buffer
	left int
}

func (w *atMost) Write(p []byte) (int, error) {
	if w.left -= len(p); w.left < 0 {
		return 0, errors.New("it prints too much")
	}
	return w.to.Write(p)
}

// checksum finds the one line for file in a list as sha256sum writes it.
func checksum(list []byte, file string) (sum [sha256.Size]byte, err error) {
	found := false
	for line := range strings.Lines(string(list)) {
		part := strings.Fields(line)
		if len(part) != 2 || strings.TrimPrefix(part[1], "*") != file {
			continue
		}
		if found {
			return sum, fmt.Errorf("%s is listed twice", file)
		}
		found = true
		data, err := hex.DecodeString(part[0])
		if err != nil || len(data) != len(sum) {
			return sum, fmt.Errorf("the checksum of %s is damaged", file)
		}
		copy(sum[:], data)
	}
	if !found {
		return sum, fmt.Errorf("%s is not listed", file)
	}
	return sum, nil
}

// unpack writes the one program in a release archive to w. Other files are passed over, but
// their bytes count too, so a small archive cannot keep this busy for long.
func unpack(archive []byte, w io.Writer, l limits) error {
	plain, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	all := &bounded{from: plain, left: l.unpacked}
	entries, found := tar.NewReader(all), false
	for {
		h, err := entries.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if path.Base(h.Name) != program {
			continue
		}
		if h.Name != program || h.Typeflag != tar.TypeReg {
			return fmt.Errorf("%q is not the plain file %s", h.Name, program)
		}
		if found {
			return fmt.Errorf("holds %s twice", program)
		}
		found = true
		if h.Size > l.program {
			return fmt.Errorf("%s is %w", program, errLarge)
		}
		if _, err := io.Copy(w, entries); err != nil {
			return err
		}
	}
	// The end of the list of files is not the end of the archive. Read on to its last check.
	if _, err := io.Copy(io.Discard, all); err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("holds no %s", program)
	}
	return nil
}

// install.sh names its temporary files differently, so neither removes those of the other.
const leftoverPrefix = ".agentchute-rex-update-"

var leftover = regexp.MustCompile(`^` + regexp.QuoteMeta(leftoverPrefix) + `[0-9]+$`)

// removeLeftovers clears up beside target after updates that were killed. What it cannot
// remove stays. So does target, which a person may have given any name, a staged one too.
func removeLeftovers(target string) {
	installed, err := os.Stat(target)
	if err != nil {
		return // nothing tells it from a file that is left over
	}
	dir := filepath.Dir(target)
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !leftover.MatchString(f.Name()) || !f.Type().IsRegular() {
			continue
		}
		info, err := f.Info()
		if err != nil || os.SameFile(info, installed) {
			continue
		}
		if owner, ok := info.Sys().(*syscall.Stat_t); ok && int(owner.Uid) == os.Geteuid() {
			os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}
