package chute

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// rex.lua as update sees it: which program it starts, and whether Rex still
// has to load what was written there.

const (
	wakePrefix   = "rex.exec({ "
	wakeSuffix   = `, "wake" })`
	reloadMarker = "reload-needed"
	// The way out of every refusal about rex.lua.
	configAdvice = "run agentchute-rex init in a team folder with the copy Rex should use"
)

// configRef is what rex.lua says about the program: whether the file exists
// and the program path in its wake line, spelled as it stands there.
type configRef struct {
	Exists  bool   `json:"exists"`
	Program string `json:"program"`
}

func wakeLine(program string) string { return wakePrefix + luaString(program) + wakeSuffix }

// renderConfig is the whole of rex.lua: the wake line, then the reopen rules.
func renderConfig(program, rules string) []byte {
	return []byte(wakeLine(program) + "\n" + rules + "\n")
}

// unquoteLua undoes luaString. It accepts only what luaString writes.
func unquoteLua(quoted string) (string, bool) {
	if len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
		return "", false
	}
	body := quoted[1 : len(quoted)-1]
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		if i+3 >= len(body) {
			return "", false
		}
		n := 0
		for _, d := range []byte(body[i+1 : i+4]) {
			if d < '0' || d > '9' {
				return "", false
			}
			n = n*10 + int(d-'0')
		}
		if n > 255 {
			return "", false
		}
		b.WriteByte(byte(n))
		i += 3
	}
	s := b.String()
	return s, luaString(s) == quoted
}

// configProgram reads the program path back from rex.lua. The file must
// begin with the one wake line that init writes: on its first line, so that
// no comment can switch it off, and nowhere again. Lua cannot be understood
// from here, so a later line counts as a second start when it has both
// rex.exec and "wake" on it; the reopen rules have no such line.
func configProgram(data []byte) (string, error) {
	first, rest, _ := strings.Cut(string(data), "\n")
	if !strings.HasPrefix(first, wakePrefix) || !strings.HasSuffix(first, wakeSuffix) || len(first) < len(wakePrefix)+len(wakeSuffix) {
		return "", errors.New("its first line does not start the wake program")
	}
	for line := range strings.SplitSeq(rest, "\n") {
		if strings.Contains(line, "rex.exec") && strings.Contains(line, `"wake"`) {
			return "", errors.New("it starts the wake program more than once")
		}
	}
	program, ok := unquoteLua(first[len(wakePrefix) : len(first)-len(wakeSuffix)])
	if !ok || !filepath.IsAbs(program) {
		return "", errors.New("its line that starts the wake program was changed by hand")
	}
	return program, nil
}

// sameProgram reports whether program, as rex.lua spells it, is the target
// itself: the same folder by identity and the same name in it. A link to the
// target is the target. A second name for the same file is not: after the
// target is replaced, that name still holds the old program.
func sameProgram(program, target string) bool {
	resolved, err := filepath.EvalSymlinks(program)
	if err != nil {
		return false
	}
	there, err := os.Stat(filepath.Dir(resolved))
	if err != nil {
		return false
	}
	here, err := os.Stat(filepath.Dir(target))
	if err != nil || !os.SameFile(there, here) {
		return false
	}
	name, want := filepath.Base(resolved), filepath.Base(target)
	if name == want {
		return true
	}
	// A disk that ignores letter case reaches one entry under several
	// spellings. Two entries that differ only in case are two files.
	if !strings.EqualFold(name, want) {
		return false
	}
	a, errA := os.Lstat(resolved)
	b, errB := os.Lstat(target)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return false
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		return false
	}
	n := 0
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), want) {
			n++
		}
	}
	return n == 1
}

const (
	maxConfig   = 1 << 20
	maxTeamList = 16 << 20
)

var (
	errNotPlain = errors.New("not a plain file")
	errTooLarge = errors.New("too large")
)

// homeDir is the home folder, opened once. update reads and writes there
// only through this handle, so the folder that was looked at is the folder
// that is written, whatever its path leads to a moment later.
type homeDir struct {
	root *os.Root
	path string
	id   fileID
}

// openHome opens a home folder that exists and makes nothing. For a missing
// one it returns an error that os.IsNotExist reports.
func openHome(path string) (*homeDir, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fmt.Errorf("%q must be a directory", path)
	}
	if before.Mode().Perm()&0022 != 0 {
		return nil, fmt.Errorf("refusing %q: directory is writable by others", path)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	id, ok := sysStat(info)
	if err != nil || !ok || !os.SameFile(before, info) {
		root.Close()
		return nil, fmt.Errorf("%q changed while it was opened", path)
	}
	return &homeDir{root, path, id}, nil
}

func (h *homeDir) close() { h.root.Close() }

// locked runs fn under the store lock, taken inside the opened folder.
// Unlike the lock of every other command, it makes and changes no folder.
//
// Every other command holds this lock for a moment only, so the wait for it
// has an end: update ignores Ctrl-C while it writes, and a stopped command
// that holds the lock would leave no way out. With no wait it is one try.
func (h *homeDir) locked(wait time.Duration, fn func() error) error {
	// An opened folder still follows a link that stays inside it, so the
	// name is looked at before and after: it must hold the plain file that
	// was opened, or nothing yet.
	notPlain := fmt.Errorf("%q is not a plain file", filepath.Join(h.path, "store.lock"))
	if before, err := h.root.Lstat("store.lock"); err == nil && !before.Mode().IsRegular() {
		return notPlain
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	// Make the file only where the name is free: a link put there in the
	// meantime is not created through, and the look afterwards refuses it.
	f, err := h.root.OpenFile("store.lock", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if errors.Is(err, os.ErrExist) {
		f, err = h.root.OpenFile("store.lock", os.O_RDWR, 0)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if now, err := h.root.Lstat("store.lock"); err != nil || !now.Mode().IsRegular() || !os.SameFile(opened, now) {
		return notPlain
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%w (it holds %q)", errStoreBusy, filepath.Join(h.path, "store.lock"))
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fn()
}

// lockWait is how long refresh waits for the store lock.
var lockWait = 10 * time.Second

var errStoreBusy = errors.New("another agentchute-rex command is still busy")

// readPlainIn reads the whole of a plain file of at most limit bytes in an
// opened folder. A link at its name is not followed: the file that is opened
// must be the plain file that the name itself held. More than limit is an
// error, not a prefix.
func readPlainIn(root *os.Root, name string, limit int64) ([]byte, os.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errNotPlain
	}
	if info.Size() > limit {
		return nil, nil, errTooLarge
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	if opened, err := file.Stat(); err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, nil, errNotPlain
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, errTooLarge
	}
	return data, info, nil
}

// replaceIn puts data under name in an opened folder: a new file under
// another name first, then a rename. A kill leaves the old file or the new
// one, never part of one.
func replaceIn(root *os.Root, name string, data []byte, mode os.FileMode) error {
	tmp := ".tmp-" + rand.Text()
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err = file.Chmod(mode); err == nil {
		_, err = file.Write(data)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

// configForUpdate reads rex.lua for update. A missing file, or no home
// folder, is the empty reference and no error. A file that is there must
// start the target: update never moves Rex to another copy of the program
// without a word. target is the running program with links resolved.
func (a App) configForUpdate(target string) (configRef, error) {
	home, err := openHome(a.Home)
	if os.IsNotExist(err) {
		return configRef{}, nil
	}
	if err != nil {
		return configRef{}, err
	}
	defer home.close()
	ref, _, err := home.config(target)
	return ref, err
}

// config is configForUpdate in the opened folder. It also returns the bytes
// it judged, so that what is compared and replaced is what was checked.
func (h *homeDir) config(target string) (configRef, []byte, error) {
	path := filepath.Join(h.path, "rex.lua")
	data, _, err := readPlainIn(h.root, "rex.lua", maxConfig)
	switch {
	case os.IsNotExist(err):
		return configRef{}, nil, nil
	case errors.Is(err, errNotPlain):
		return configRef{}, nil, fmt.Errorf("%q is not a plain file, and this program is %q: %s", path, target, configAdvice)
	case errors.Is(err, errTooLarge):
		return configRef{}, nil, fmt.Errorf("%q is too large to be the file that init writes, and this program is %q: %s", path, target, configAdvice)
	case err != nil:
		return configRef{}, nil, err
	}
	program, err := configProgram(data)
	if err != nil {
		return configRef{}, nil, fmt.Errorf("%q cannot be used, %v, and this program is %q: %s", path, err, target, configAdvice)
	}
	if !sameProgram(program, target) {
		return configRef{}, nil, fmt.Errorf("%q starts %q, but this program is %q: %s", path, program, target, configAdvice)
	}
	return configRef{Exists: true, Program: program}, data, nil
}

// teams reads the team list without repairing it, sorted and without
// doubles. No list is no team. A damaged list is an error, in the words of
// loadTeams.
func (h *homeDir) teams() ([]string, error) {
	path := filepath.Join(h.path, "teams.json")
	data, _, err := readPlainIn(h.root, "teams.json", maxTeamList)
	switch {
	case os.IsNotExist(err):
		return nil, nil
	case errors.Is(err, errNotPlain):
		return nil, fmt.Errorf("%s is not a regular file", path)
	case err != nil:
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var teams []string
	if err := json.Unmarshal(data, &teams); err != nil || teams == nil {
		return nil, fmt.Errorf("invalid team list %q, run agentchute-rex init in each team folder", path)
	}
	slices.Sort(teams)
	return slices.Compact(teams), nil
}

func reloadText() []byte { return []byte(time.Now().UTC().Format(time.RFC3339Nano) + "\n") }

// markReload remembers that Rex has to load rex.lua again. Call it under the
// store lock, before the changed file is written.
func markReload(home string) error {
	return replace(filepath.Join(home, reloadMarker), reloadText(), 0600)
}

func (h *homeDir) markReload() error { return replaceIn(h.root, reloadMarker, reloadText(), 0600) }

// reloadPending reports whether a reload is still owed, as far as we know.
func reloadPending(home string) (bool, error) {
	info, err := os.Lstat(filepath.Join(home, reloadMarker))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

// acknowledgeReload clears the reminder when Rex's own config has started the
// wake program at began, which is what a reload or a Rex start does. A marker
// written about then or later stays: file times can lag the clock, and Rex
// reads rex.lua a moment before it starts us, so only a marker at least a
// second older than the start was certainly written before that read.
//
// This is a reminder, not proof. The wake line runs before the rules in
// rex.lua, so a config that fails after it clears the marker all the same.
// An error here is about the reminder only and should not stop a wake start.
func acknowledgeReload(home string, began time.Time) error {
	if pending, err := reloadPending(home); err != nil || !pending {
		return err
	}
	h, err := openHome(home)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer h.close()
	// One try only: Rex waits for the wake line at its start, and the
	// reminder can as well be cleared at the next one.
	return h.locked(0, func() error {
		info, err := h.root.Lstat(reloadMarker)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.ModTime().After(began.Add(-time.Second)) {
			return nil
		}
		return h.root.Remove(reloadMarker)
	})
}
