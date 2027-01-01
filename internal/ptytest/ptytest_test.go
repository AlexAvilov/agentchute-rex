//go:build darwin || linux

package ptytest

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// read collects what a terminal shows until its last program has ended.
func read(f *os.File) <-chan string {
	out := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(f) // Linux ends with an error, macOS without
		out <- strings.ReplaceAll(string(data), "\r\n", "\n")
	}()
	return out
}

func result[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(20 * time.Second):
		t.Fatalf("no %s after 20 seconds", what)
		panic("unreachable")
	}
}

func wait(t *testing.T, r *Run) int {
	t.Helper()
	done := make(chan int, 1)
	go func() {
		code, err := r.Wait()
		if err != nil {
			code = -1
		}
		done <- code
	}()
	return result(t, "exit code", done)
}

func TestUpdateTerminalStart(t *testing.T) {
	// The program must lead a session of its own on the new terminal: /dev/tty opens, and its
	// process group is the one in front.
	cmd := exec.Command("/bin/sh", "-c", `read word </dev/tty; ps -o pid=,pgid=,tpgid= -p $$; echo "got $word"`)
	terminal, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	shown := read(terminal)
	terminal.WriteString("hello\n")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	lines := strings.Split(strings.TrimSpace(result(t, "output", shown)), "\n")
	if len(lines) != 3 || lines[2] != "got hello" || strings.Join(strings.Fields(lines[1]), " ") != pid+" "+pid+" "+pid {
		t.Errorf("program %s on its terminal showed %q", pid, lines)
	}
}

func TestUpdateTerminalShell(t *testing.T) {
	// fd 3 and 4 belong to the stand-in shell. A test that counts open files must not see them.
	cmd := exec.Command("/bin/sh", "-c", `ps -o pid=,pgid=,tpgid= -p $$; (: >&3) 2>/dev/null && echo leak 3; (: >&4) 2>/dev/null && echo leak 4; echo "$WORD $PWD"; exit 7`)
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "WORD=plain")
	r, err := Shell(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	shown := read(r.Terminal)
	if code := wait(t, r); code != 7 {
		t.Errorf("exit code %d", code)
	}
	pid := strconv.Itoa(r.PID)
	lines := strings.Split(strings.TrimSpace(result(t, "output", shown)), "\n")
	if len(lines) != 2 || lines[1] != "plain /" || strings.Join(strings.Fields(lines[0]), " ") != pid+" "+pid+" "+pid {
		t.Errorf("program %s below the shell showed %q", pid, lines)
	}
}

func TestUpdateTerminalShellParents(t *testing.T) {
	// The test itself may run below an agent. What Shell starts must not.
	r, err := Shell(exec.Command("/bin/sh", "-c", `p=$PPID; while [ "${p:-0}" -gt 1 ]; do echo $p; p=$(ps -o ppid= -p $p | tr -d ' '); done`))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	shown := read(r.Terminal)
	wait(t, r)
	parents := strings.Fields(result(t, "parents", shown))
	if len(parents) == 0 {
		t.Fatal("no parents listed")
	}
	for _, pid := range parents {
		if pid == strconv.Itoa(os.Getpid()) {
			t.Errorf("the test %s is among the parents %v", pid, parents)
		}
	}
}

func TestUpdateTerminalShellInput(t *testing.T) {
	from, to, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to.WriteString("from the pipe\n")
	to.Close()
	cmd := exec.Command("/bin/cat")
	cmd.Stdin = from
	r, err := Shell(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	shown := read(r.Terminal)
	if code, text := wait(t, r), result(t, "output", shown); code != 0 || text != "from the pipe\n" {
		t.Errorf("exit %d, output %q", code, text)
	}
}

func TestUpdateTerminalKeysAndMuchOutput(t *testing.T) {
	// Ctrl-C must reach the program in front as it does from a keyboard, and nothing printed
	// just before the end may be lost.
	r, err := Shell(exec.Command("/bin/sh", "-c", `trap 'i=0; while [ $i -lt 3000 ]; do echo "line $i"; i=$((i+1)); done; exit 3' INT; echo ready; while :; do sleep 1; done`))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	seen, buf := []byte(nil), make([]byte, 100)
	for !bytes.Contains(seen, []byte("ready")) {
		n, err := r.Terminal.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, buf[:n]...)
	}
	shown := read(r.Terminal)
	r.Terminal.Write([]byte{3})
	if code, text := wait(t, r), result(t, "output", shown); code != 3 || !strings.HasSuffix(text, "line 2999\n") || strings.Count(text, "line ") != 3000 {
		t.Errorf("exit %d, %d bytes, end %q", code, len(text), text[max(0, len(text)-40):])
	}
}

// A test that gives up closes the program while another goroutine still waits for it.
func TestUpdateTerminalCloseDuringWait(t *testing.T) {
	r, err := Shell(exec.Command("/bin/sleep", "60"))
	if err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 2)
	for range cap(code) {
		go func() {
			c, _ := r.Wait()
			code <- c
		}()
	}
	time.Sleep(50 * time.Millisecond)
	r.Close()
	for range cap(code) {
		if c := result(t, "exit code", code); c != 128+9 {
			t.Errorf("exit code %d", c)
		}
	}
	r.Close()
}

// A helper that was not started by Shell says so and starts nothing.
func TestUpdateTerminalHelperAlone(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{launcher, shell + "1"} {
		out, err := exec.Command(self, role, "/bin/echo", "echo", "started").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "ptytest: file 3") || strings.Contains(string(out), "started") {
			t.Errorf("%s alone: %v, %q", role, err, out)
		}
	}
}

func TestUpdateTerminalClose(t *testing.T) {
	r, err := Shell(exec.Command("/bin/sleep", "60"))
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	r.Close()
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("Close took %s", took)
	}
	if err := exec.Command("/bin/sh", "-c", "kill -0 "+strconv.Itoa(r.PID)).Run(); err == nil {
		t.Error("the program still runs after Close")
	}
	if _, err := Shell(exec.Command("/no such program")); err == nil {
		t.Error("a missing program started")
	}
}
