package chute

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/AlexAvilov/agentchute-rex/internal/lock"
	"github.com/AlexAvilov/agentchute-rex/internal/release"
)

// Format 1 travels from one release to any later one. Only the descriptor
// numbers cross in the environment, never the list or an approval flag.
const updateFDs = "AGENTCHUTE_REX_UPDATE_FDS"

type handoff struct {
	Format  int           `json:"format"`
	From    string        `json:"from"`
	Target  string        `json:"target"`
	Files   approvedFiles `json:"files"`
	Skipped int           `json:"skipped"`
}

func installedPath() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func lockTarget(target string) (*os.File, error) {
	dir := filepath.Dir(target)
	// W_OK | X_OK. A rename needs both write and search permission.
	if err := syscall.Access(dir, 3); err != nil {
		return nil, fmt.Errorf("cannot write in %q: %w", dir, err)
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("Another update is running.")
		}
	}
	return nil, fmt.Errorf("cannot lock the program folder %q: %w", dir, err)
}

func checkFolder(lock *os.File, target string) error {
	opened, err := lock.Stat()
	dir, statErr := os.Lstat(filepath.Dir(target))
	if err != nil || statErr != nil || !opened.IsDir() || !os.SameFile(opened, dir) {
		return errors.New("the program folder changed")
	}
	return nil
}

// Probe on a separate descriptor. Never take another exclusive lock or
// change the one inherited from update.
func checkInheritedLock(f *os.File, target string) error {
	if err := checkFolder(f, target); err != nil {
		return err
	}
	held, err := lock.Held(filepath.Dir(target))
	if err != nil {
		return err
	}
	if !held {
		return errors.New("the program folder is not locked")
	}
	return nil
}

func checkProgram(path string, before os.FileInfo) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, before) ||
		info.Mode() != before.Mode() || info.Size() != before.Size() || !info.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("the program %q changed", path)
	}
	if int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return fmt.Errorf("you do not own %q", path)
	}
	return nil
}

// The list may be larger than teams.json after adding names and identities.
// Check the bound on both sides so we never install with an unreadable list.
const maxUpdateList = 8 * maxTeamList

func prepareList(h handoff) (*os.File, error) {
	if h.Files.Teams == nil {
		h.Files.Teams = []approvedTeam{}
	}
	f, err := os.CreateTemp("", "agentchute-rex-*")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(f.Name()); err == nil {
		err = f.Chmod(0600)
	}
	if err == nil {
		err = writeUpdateList(f, h)
	}
	if err == nil {
		err = f.Sync()
	}
	// Check the exact record that refresh will get while we can still stop.
	// JSON can silently replace a non-UTF-8 byte in a file name.
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err == nil {
		var got handoff
		got, err = readUpdateList(f, h.Target)
		if err == nil && !reflect.DeepEqual(got, h) {
			err = errors.New("a path changed when the list was saved")
		}
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Only these two descriptors may survive the exec. On the receiving side
// restore close-on-exec before even the first call to Rex or ps.
func closeOnExec(fd int, on bool) error {
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
	if errno != 0 {
		return errno
	}
	if on {
		flags |= syscall.FD_CLOEXEC
	} else {
		flags &^= syscall.FD_CLOEXEC
	}
	_, _, errno = syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_SETFD, flags)
	if errno != 0 {
		return errno
	}
	return nil
}

func replaceAndExec(lock *os.File, stage release.Staged, h handoff, out io.Writer, before os.FileInfo, tag string) error {
	list, err := prepareList(h)
	if err != nil {
		return fmt.Errorf("cannot save the list of team folders: %w", err)
	}
	defer list.Close()
	if err := checkFolder(lock, h.Target); err != nil {
		return err
	}
	if err := checkProgram(h.Target, before); err != nil {
		return err
	}
	if err := checkProgram(stage.Path, stage.Info); err != nil {
		return err
	}
	lf, sf := int(lock.Fd()), int(list.Fd())
	env := append(os.Environ(), fmt.Sprintf("%s=%d,%d", updateFDs, lf, sf))
	if err := closeOnExec(lf, false); err != nil {
		return err
	}
	if err := closeOnExec(sf, false); err != nil {
		return err
	}

	signal.Ignore(os.Interrupt, syscall.SIGHUP)
	defer signal.Reset(os.Interrupt, syscall.SIGHUP)
	if err := os.Rename(stage.Path, h.Target); err != nil {
		return err
	}
	fmt.Fprintf(out, "Program is now %s (was %s). Updating the team files...\n", tag, h.From)
	// The old executable may now have a different name, or none at all.
	err = syscall.Exec(h.Target, []string{h.Target, "refresh"}, env)
	return updateFailure(tag, h.Target, true, err)
}

var errUpdateList = errors.New("refresh needs the list of team folders from update")

func inheritUpdate() (*os.File, *os.File, error) {
	a, b, ok := strings.Cut(os.Getenv(updateFDs), ",")
	os.Unsetenv(updateFDs)
	lf, e1 := strconv.ParseInt(a, 10, 32)
	sf, e2 := strconv.ParseInt(b, 10, 32)
	if !ok || e1 != nil || e2 != nil || lf <= 2 || sf <= 2 || lf == sf || strconv.FormatInt(lf, 10) != a || strconv.FormatInt(sf, 10) != b {
		return nil, nil, errUpdateList
	}
	if err := closeOnExec(int(lf), true); err != nil {
		return nil, nil, errUpdateList
	}
	if err := closeOnExec(int(sf), true); err != nil {
		return nil, nil, errUpdateList
	}
	return os.NewFile(uintptr(lf), "program folder"), os.NewFile(uintptr(sf), "team list"), nil
}

// Unmarshal alone accepts missing, repeated and case-folded names and
// null in place of a number. Check the exact fields, in any order, too.
func listFields(d *json.Decoder, names ...string) bool {
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		i := slices.Index(names, name)
		if err != nil || !ok || i < 0 {
			return false
		}
		names = slices.Delete(names, i, i+1)
		switch name {
		case "files":
			if !listFields(d, "home", "config", "teams") {
				return false
			}
		case "home":
			if !listFields(d, "exists", "dev", "ino") {
				return false
			}
		case "config":
			if !listFields(d, "exists", "program") {
				return false
			}
		case "teams":
			if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
				return false
			}
			for d.More() {
				if !listFields(d, "path", "dev", "ino") {
					return false
				}
			}
			if tok, err := d.Token(); err != nil || tok != json.Delim(']') {
				return false
			}
		default:
			if tok, err := d.Token(); err != nil || tok == nil {
				return false
			}
		}
	}
	tok, err := d.Token()
	return len(names) == 0 && err == nil && tok == json.Delim('}')
}

func readUpdateList(f *os.File, target string) (handoff, error) {
	var h handoff
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxUpdateList {
		return h, errUpdateList
	}
	st := info.Sys().(*syscall.Stat_t)
	if st.Nlink != 0 || int(st.Uid) != os.Geteuid() {
		return h, errUpdateList
	}
	data, err := io.ReadAll(io.LimitReader(f, maxUpdateList+1))
	if err != nil || int64(len(data)) != info.Size() || !utf8.Valid(data) ||
		!bytes.HasSuffix(data, []byte("\n")) || bytes.Count(data, []byte("\n")) != 1 ||
		json.Unmarshal(data, &h) != nil || !listFields(json.NewDecoder(bytes.NewReader(data)), "format", "from", "target", "files", "skipped") {
		return h, errUpdateList
	}
	_, versionErr := release.Compare(h.From, h.From)
	home, config := h.Files.Home, h.Files.Config
	if h.Format != 1 || versionErr != nil || h.Target != target || h.Skipped < 0 || h.Skipped > maxTeamList ||
		(!home.Exists && (home != (homeRef{}) || config.Exists || len(h.Files.Teams) != 0)) ||
		(config.Exists && (!filepath.IsAbs(config.Program) || strings.IndexByte(config.Program, 0) >= 0)) || (!config.Exists && config.Program != "") {
		return h, errUpdateList
	}
	seen := make(map[string]bool)
	for _, team := range h.Files.Teams {
		if !filepath.IsAbs(team.Path) || strings.IndexByte(team.Path, 0) >= 0 || filepath.Clean(team.Path) != team.Path || seen[team.Path] {
			return h, errUpdateList
		}
		seen[team.Path] = true
	}
	// Membership and identity are checked again under the store lock.
	return h, nil
}
