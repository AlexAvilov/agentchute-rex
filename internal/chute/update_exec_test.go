package chute

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/AlexAvilov/agentchute-rex/internal/release"
)

func TestUpdateList(t *testing.T) {
	h := handoff{Format: 1, From: "v0.1.3", Target: "/bin/example", Skipped: 2, Files: approvedFiles{
		Home: homeRef{true, 42, 10}, Config: configRef{true, "/alias"},
		Teams: []approvedTeam{{"/one", 2, 7}, {"/two", 2, 8}},
	}}
	f, err := prepareList(h)
	must(t, err)
	defer f.Close()
	raw, err := io.ReadAll(f)
	must(t, err)
	const want = `{"format":1,"from":"v0.1.3","target":"/bin/example","files":{"home":{"exists":true,"dev":42,"ino":10},"teams":[{"path":"/one","dev":2,"ino":7},{"path":"/two","dev":2,"ino":8}],"config":{"exists":true,"program":"/alias"}},"skipped":2}` + "\n"
	if string(raw) != want {
		t.Fatalf("format 1 changed: %s", raw)
	}
	readList := func(body string) (handoff, error) {
		t.Helper()
		must(t, f.Truncate(0))
		_, err := f.WriteAt([]byte(body), 0)
		must(t, err)
		_, err = f.Seek(0, io.SeekStart)
		must(t, err)
		return readUpdateList(f, h.Target)
	}
	for _, text := range []string{want, strings.Replace(want, `"dev":2,"ino":7`, `"ino":7, "dev":2`, 1)} {
		if got, err := readList(text); err != nil || !reflect.DeepEqual(got, h) {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	for _, bad := range [][2]string{
		{`"format":1`, `"format":2`}, {`"format":1`, `"format":1,"format":1`},
		{`"files"`, `"Files"`}, {`"home":`, `"extra":0,"home":`},
		{`"exists":true,`, ""}, {`"program":`, `"program":"/first","program":`},
		{`"dev":2`, `"dev":null`}, {`"ino":8`, `"ino":"8"`}, {`"ino":7`, `"ino":7,"ino":7`},
		{`"skipped":2`, `"skipped":-1`}, {`,"skipped":2`, ""},
		{"/alias", "alias"}, {"/bin/example", "/another"}, {"v0.1.3", "dev"},
		{"/one", "not absolute"}, {"/two", "/one"}, {"/two", "/some/../other"},
		{"\n", ""}, {"\n", "\n{}\n"}, {"\n", "\n\n"},
	} {
		body := strings.Replace(want, bad[0], bad[1], 1)
		if body == want {
			t.Fatalf("not in input: %q", bad[0])
		}
		if _, err := readList(body); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
	must(t, f.Chmod(0644))
	if _, err := readList(want); err == nil {
		t.Fatal("accepted shared list")
	}
	path := filepath.Join(t.TempDir(), "named")
	write(t, path, want, 0600)
	named, err := os.Open(path)
	must(t, err)
	defer named.Close()
	if _, err := readUpdateList(named, h.Target); err == nil {
		t.Fatal("accepted a named list")
	}
}

func TestUpdateListRoundTrip(t *testing.T) {
	h := handoff{Format: 1, From: "v0.1.3", Target: "/bin/example", Files: approvedFiles{
		Home: homeRef{true, 42, 10}, Config: configRef{true, "/alias\xff"},
	}}
	if f, err := prepareList(h); err == nil {
		f.Close()
		t.Fatal("lost a byte in the configured path")
	}
	h.Files.Config = configRef{}
	h.Target += "/\xff"
	if f, err := prepareList(h); err == nil {
		f.Close()
		t.Fatal("lost a byte in the program path")
	}
}

func TestUpdateLockAndDescriptors(t *testing.T) {
	dir := tempDir(t)
	target := filepath.Join(dir, "prog")
	unlocked, err := os.Open(dir)
	must(t, err)
	defer unlocked.Close()
	if err := checkInheritedLock(unlocked, target); err == nil {
		t.Fatal("accepted an unlocked directory")
	}
	lock, err := lockTarget(target)
	must(t, err)
	defer lock.Close()
	if _, err := lockTarget(target); err == nil || err.Error() != "Another update is running." {
		t.Fatal("competing lock", err)
	}
	if err := checkInheritedLock(lock, filepath.Join(tempDir(t), "other")); err == nil {
		t.Fatal("wrong directory")
	}
	list, err := prepareList(handoff{Format: 1, From: "v1.0.0", Target: target})
	must(t, err)
	defer list.Close()
	for _, setting := range []string{"", "0,1", "2,4", "3,3", "4", "5,6,7", "-1,4", "4294967297,8", "5,999999999999999999999"} {
		t.Setenv(updateFDs, setting)
		if _, _, err := inheritUpdate(); err == nil {
			t.Errorf("accepted %q", setting)
		}
	}

	// Dup gives the two files other numbers with close-on-exec clear.
	lf, err := syscall.Dup(int(lock.Fd()))
	must(t, err)
	sf, err := syscall.Dup(int(list.Fd()))
	must(t, err)
	t.Setenv(updateFDs, fmt.Sprintf("%d,%d", lf, sf))
	l, f, err := inheritUpdate()
	must(t, err)
	defer l.Close()
	defer f.Close()
	if _, ok := os.LookupEnv(updateFDs); ok {
		t.Fatal("left descriptor numbers in the environment")
	}
	must(t, checkInheritedLock(l, target))
	if _, err := readUpdateList(f, target); err != nil {
		t.Fatal(err)
	}
	for _, fd := range []int{lf, sf} {
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
		if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
			t.Fatal("descriptor would leak", fd, errno)
		}
	}
}

// A failed exec still has to name the version and the saved program path.
// The replacement here is data in a disposable folder, never a program.
func TestUpdateReplacementChecks(t *testing.T) {
	dir := tempDir(t)
	target := filepath.Join(dir, "prog")
	stage := filepath.Join(dir, "new")
	write(t, target, "old", 0600)
	write(t, stage, "new", 0600)
	before, err := os.Stat(target)
	must(t, err)
	after, err := os.Stat(stage)
	must(t, err)
	lock, err := lockTarget(target)
	must(t, err)
	defer lock.Close()
	h := handoff{Format: 1, From: "v1.0.0", Target: target}
	var out bytes.Buffer
	run := func() error {
		return replaceAndExec(lock, release.Staged{Path: stage, Info: after}, h, &out, before, "v2.0.0")
	}
	for _, path := range []string{target, stage} {
		must(t, os.Rename(path, path+".original"))
		write(t, path, "changed", 0600)
		if err := run(); err == nil || out.Len() != 0 || read(t, path) != "changed" {
			t.Fatal(path, err, out.String())
		}
		must(t, os.Rename(path+".original", path))
	}
	err = run()
	if !errors.Is(err, syscall.EACCES) || !strings.Contains(err.Error(), "Run "+target+" update again to finish") || !strings.Contains(err.Error(), "Updated agentchute-rex to v2.0.0, but") {
		t.Fatal(err)
	}
	if read(t, target) != "new" || out.String() != "Program is now v2.0.0 (was v1.0.0). Updating the team files...\n" {
		t.Fatal(out.String())
	}
}
