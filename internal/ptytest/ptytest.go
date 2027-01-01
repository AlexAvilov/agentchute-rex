//go:build darwin || linux

// Package ptytest gives tests a private terminal and starts programs on it. Only tests may
// import it: its init runs the helper processes of Shell inside the test binary.
package ptytest

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// Open returns both ends of a new terminal. Programs use the second one.
func Open() (master, slave *os.File, err error) {
	// Without O_NOCTTY a test that leads its own session would take the terminal as its own.
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	name, err := unlock(master)
	if err == nil {
		slave, err = os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

// Start runs cmd as the leader of a new session on a new terminal. The terminal stands in
// for each of the three standard files that cmd leaves empty. The caller reads the returned
// end, or a program that prints much stops, and calls cmd.Wait.
func Start(cmd *exec.Cmd) (*os.File, error) {
	master, slave, err := Open()
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	if cmd.Stdin == nil {
		cmd.Stdin = slave
	}
	if cmd.Stdout == nil {
		cmd.Stdout = slave
	}
	if cmd.Stderr == nil {
		cmd.Stderr = slave
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, slave)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 2 + len(cmd.ExtraFiles)}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	return master, nil
}

// ioctl takes a pointer, not a number, so that Go keeps the buffer where it is during the call.
func ioctl(f *os.File, request uintptr, buffer unsafe.Pointer) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	err = raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(buffer))
	})
	if err == nil && errno != 0 {
		err = errno
	}
	return err
}
