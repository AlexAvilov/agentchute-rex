package wake

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Stand in for the process of the old script. Only its exclusive lock
// means the script is running. The files survive a normal exit.
func holdWake(t *testing.T, home string) *os.File {
	t.Helper()
	lock, err := os.OpenFile(filepath.Join(home, "wake.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	return lock
}

func TestUpdateWakeInspect(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "wake.lua")
	check := func(wantRunning, wantDirty bool) {
		t.Helper()
		running, dirty, err := Inspect(home)
		if running != wantRunning || dirty != wantDirty || err != nil {
			t.Fatalf("Inspect: %t %t %v", running, dirty, err)
		}
	}
	check(false, false)
	holder := holdWake(t, home)
	check(true, true)
	if err := os.WriteFile(file, script, 0600); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	if err := os.WriteFile(file, append([]byte(string(script)), 0), 0600); err != nil {
		t.Fatal(err)
	}
	check(true, true)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("another-file", file); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Inspect(home); err == nil {
		t.Fatal("followed a wake.lua symlink")
	}
	holder.Close()
	check(false, false)
}

func TestUpdateNoWake(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root) // There is no Rex. None is needed.
	for _, home := range []string{filepath.Join(root, "missing"), root} {
		if state, err := Handover(context.Background(), home, "unused"); state != Absent || err != nil {
			t.Fatal(state, err)
		}
	}
	if files, err := os.ReadDir(root); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
	holdWake(t, root).Close()
	if state, err := Handover(context.Background(), root, "unused"); state != Absent || err != nil {
		t.Fatal(state, err)
	}
}

// The running holder never answers. Interrupt just the wait after the
// replacement has been requested.
func TestUpdateCancelWake(t *testing.T) {
	home := t.TempDir()
	holdWake(t, home)
	t.Setenv("PATH", home)
	program := filepath.Join(home, "rex")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho started > requested\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(home, "requested")); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if state, err := Handover(ctx, home, program); state != Pending || !errors.Is(err, context.Canceled) {
		t.Fatal(state, err)
	}
	if Status(home) != nil {
		t.Fatal("cancellation stopped the old script")
	}
}

func TestUpdateWaiter(t *testing.T) {
	t.Setenv(waiterID, "")
	if IsWaiter() || FromConfig() {
		t.Fatal("test is not a waiter or Rex")
	}
	t.Setenv(waiterID, "t123 host=away")
	if !IsWaiter() || FromConfig() {
		t.Fatal("waiter mistaken for a config start")
	}
}

// Drive the real wake subcommand in the detached process. The stand-in
// Rex handles only the two local calls the waiter must make.
func TestUpdateWakeHandover(t *testing.T) {
	home := t.TempDir()
	program := filepath.Join(home, "agentchute-rex")
	build := exec.Command(goPath, "build", "-o", program, "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("PATH", home+":/usr/bin:/bin")
	t.Setenv("AGENTCHUTE_REX_HOME", home)
	t.Setenv("REX_SERVER", "unix:///private-test")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("rex", `#!/bin/sh
echo "$*" >> "$AGENTCHUTE_REX_HOME/calls"
case "$*" in
 "--autostart=false api call server.status")
  echo '{"listeners":[{"primary":true,"endpoint":"local"}]}' ;;
 "--autostart=false do "*"wake.lua --all "*)
  for arg do case "$arg" in id=*) id=${arg#id=};; esac; done
  echo "watching $id local"
  for n in 1 2 3 4 5; do test -e finished && break; sleep 1; done ;;
 *) exit 1 ;;
esac
`)
	write("hosts.json", `{"sleeping":{"ID":"one"}}`)
	write("wake.log", "watching previous local\n")
	write("wake.lua", "old")
	write("wake.token", "previous")
	write("rex.lua", "unchanged")
	old := holdWake(t, home)
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(home, name)); return string(b) }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Cooperate as wake.lua does, ending only when the token changes.
	released := make(chan struct{})
	go func() {
		defer close(released)
		for ctx.Err() == nil {
			if token := read("wake.token"); token != "" && token != "previous" {
				old.Close()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	state, err := Handover(ctx, home, program)
	cancel()
	<-released
	defer func() {
		write("finished", "")
		limit := time.Now().Add(3 * time.Second)
		for Status(home) == nil && time.Now().Before(limit) {
			time.Sleep(10 * time.Millisecond)
		}
		if Status(home) == nil {
			t.Error("stand-in did not exit")
		}
	}()
	if err != nil || state != TakenOver {
		t.Fatalf("handover %d %v, log %s, calls %s", state, err, read("wake.log"), read("calls"))
	}
	if running, differs, err := Inspect(home); !running || differs || err != nil {
		t.Error(running, differs, err)
	}
	if read("rex.lua") != "unchanged" {
		t.Error("rewrote rex.lua")
	}
	if calls := read("calls"); strings.Count(calls, "\n") != 2 || strings.Contains(calls, "sleeping") {
		t.Errorf("unexpected calls: %s", calls)
	}
	if links, err := filepath.Glob(filepath.Join(home, "link-*")); err != nil || len(links) > 0 {
		t.Fatal(links, err)
	}
}
