//go:build darwin || linux

package ptytest

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A Run is a program started as a shell in a terminal pane starts it.
type Run struct {
	Terminal *os.File // the other end of its terminal: read it all the time, write keys to it
	PID      int
	ended    chan struct{} // closed once code and err are set
	code     int
	err      error
}

// First arguments of the two helper processes. go test starts no test binary with them. The
// second is followed by the PID of the launcher.
const launcher, shell = "ptytest-launcher", "ptytest-shell-below-"

// Shell starts cmd as the foreground job of a stand-in shell on a new terminal. Neither the
// shell nor cmd has the test, or an agent that runs the test, among its parents: a launcher
// starts the shell and ends, so the system gives the shell another parent. Path, Args, Env
// and Dir of cmd are used, and Stdin when it is a file. The rest is the terminal.
func Shell(cmd *exec.Cmd) (*Run, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	master, slave, err := Open()
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	status, report, err := os.Pipe()
	if err != nil {
		master.Close()
		return nil, err
	}
	defer report.Close()
	start := exec.Command(self, append([]string{launcher, cmd.Path}, cmd.Args...)...)
	start.Env, start.Dir = cmd.Env, cmd.Dir
	start.Stdin, start.Stdout, start.Stderr = slave, slave, slave
	start.ExtraFiles = []*os.File{report, slave}
	if input, ok := cmd.Stdin.(*os.File); ok {
		start.ExtraFiles[1] = input
	}
	r := &Run{Terminal: master, ended: make(chan struct{})}
	lines := bufio.NewReader(status)
	if err = start.Run(); err == nil {
		report.Close()
		r.PID, err = next(lines, "pid")
	}
	if err != nil {
		status.Close()
		master.Close()
		return nil, fmt.Errorf("start %s: %w", cmd.Path, err)
	}
	go func() {
		r.code, r.err = next(lines, "exit")
		status.Close()
		close(r.ended)
	}()
	return r, nil
}

// next reads one line of the shell, such as "pid 123".
func next(lines *bufio.Reader, word string) (number int, err error) {
	line, err := lines.ReadString('\n')
	if err != nil {
		return 0, err
	}
	if _, err := fmt.Sscanf(line, word+" %d\n", &number); err != nil || number < 0 {
		return 0, errors.New(strings.TrimSpace(line))
	}
	return number, nil
}

// Wait returns the exit code, or 128 and the signal that ended the program, as shells do.
func (r *Run) Wait() (int, error) {
	<-r.ended
	return r.code, r.err
}

// Close ends a program that still runs and gives the terminal back. Another goroutine may
// be in Wait.
func (r *Run) Close() {
	select {
	case <-r.ended:
	default:
		if r.PID > 0 { // 0 would name the group of the test itself
			syscall.Kill(-r.PID, syscall.SIGKILL)
		}
		select {
		case <-r.ended:
		case <-time.After(5 * time.Second):
		}
	}
	r.Terminal.Close()
}

// init is the launcher or the shell when the test binary was started as one.
func init() {
	if len(os.Args) < 4 {
		return
	}
	parent, isShell := strings.CutPrefix(os.Args[1], shell)
	if !isShell && os.Args[1] != launcher {
		return
	}
	// Shell passes a pipe as file 3 and the input as file 4. On Linux the Go runtime may have
	// opened a file of its own as 3 (cpu.max of the control group), so file 3 has to be a pipe.
	for fd := 3; fd <= 4; fd++ {
		var st syscall.Stat_t
		err := syscall.Fstat(fd, &st)
		if err == nil && fd == 3 && st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
			err = errors.New("not the pipe that Shell passes")
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "ptytest: file %d: %v\n", fd, err)
			os.Exit(1)
		}
		syscall.CloseOnExec(fd)
	}
	// The program gets its three standard files and nothing else.
	report, input := os.NewFile(3, "report"), os.NewFile(4, "input")
	if !isShell {
		next := exec.Command(os.Args[0], append([]string{shell + strconv.Itoa(os.Getpid())}, os.Args[2:]...)...)
		next.Stdin, next.Stdout, next.Stderr = os.Stdin, os.Stdout, os.Stderr
		next.ExtraFiles = []*os.File{report, input}
		next.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
		if err := next.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	// The program must not start before the launcher is gone, or it still finds the test above it.
	for wait := 0; strconv.Itoa(os.Getppid()) == parent; wait++ {
		if wait == 10000 {
			fmt.Fprintln(report, "the launcher does not end")
			os.Exit(1)
		}
		time.Sleep(time.Millisecond)
	}
	job := &exec.Cmd{Path: os.Args[2], Args: os.Args[3:], Stdin: input, Stdout: os.Stdout, Stderr: os.Stderr}
	job.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Foreground: true}
	if err := job.Start(); err != nil {
		fmt.Fprintln(report, strings.ReplaceAll(err.Error(), "\n", " "))
		os.Exit(1)
	}
	fmt.Fprintf(report, "pid %d\n", job.Process.Pid)
	job.Wait()
	status := job.ProcessState.Sys().(syscall.WaitStatus)
	code := status.ExitStatus()
	if status.Signaled() {
		code = 128 + int(status.Signal())
	}
	fmt.Fprintf(report, "exit %d\n", code)
	os.Exit(0)
}
