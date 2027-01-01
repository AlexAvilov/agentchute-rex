package chute

import (
	"io"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func ttyIoctl(fd int, request uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), request, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func inForeground(fd int) bool {
	var group int32
	return ttyIoctl(fd, syscall.TIOCGPGRP, unsafe.Pointer(&group)) == nil &&
		group > 0 && int(group) == syscall.Getpgrp()
}

// A pipe can answer TIOCGPGRP on macOS. Require a terminal on stdin
// as well as our own foreground process group on both descriptors.
func withUpdateTTY(action func(int) error) error {
	signal.Ignore(syscall.SIGTTIN, syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTIN, syscall.SIGTTOU)
	var st syscall.Stat_t
	if syscall.Fstat(0, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFCHR || !terminalInput() || !inForeground(0) {
		return errUpdatePane
	}
	// os.File.Fd can put the descriptor back into blocking mode.
	fd, err := syscall.Open("/dev/tty", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return errUpdatePane
	}
	defer syscall.Close(fd)
	if fd >= syscall.FD_SETSIZE || !inForeground(fd) {
		return errUpdatePane
	}
	if action == nil {
		return nil
	}
	return action(fd)
}

// Select clears the bit on timeout. Darwin and Linux differ in both
// Select's return values and the size of a word in FdSet.
func ttyReady(fd int, writing bool, deadline time.Time) (bool, error) {
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return false, nil
		}
		tv := syscall.NsecToTimeval(left.Nanoseconds())
		var set syscall.FdSet
		const width = int(unsafe.Sizeof(set.Bits[0])) * 8
		set.Bits[fd/width] = 1 << uint(fd%width)
		var in, out *syscall.FdSet
		if writing {
			out = &set
		} else {
			in = &set
		}
		err := selectTTY(fd+1, in, out, &tv)
		if err != syscall.EINTR {
			return set.Bits[fd/width] != 0, err
		}
	}
}

func writeTTY(fd int, text string, deadline time.Time) error {
	data := []byte(text)
	for len(data) > 0 {
		n, err := syscall.Write(fd, data)
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN {
			ready, waitErr := ttyReady(fd, true, deadline)
			if waitErr != nil {
				return waitErr
			}
			if !ready {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// Only a complete affirmative line typed at the terminal counts.
func askUpdate(plan, question string, wait time.Duration) (bool, error) {
	yes := false
	err := withUpdateTTY(func(fd int) error {
		deadline := time.Now().Add(wait)
		if err := writeTTY(fd, plan, deadline); err != nil {
			return err
		}
		if err := flushInput(fd); err != nil {
			return err
		}
		if err := writeTTY(fd, question, deadline); err != nil {
			return err
		}
		deadline = time.Now().Add(wait)
		var line [16]byte
		for used := 0; used < len(line); {
			ready, err := ttyReady(fd, false, deadline)
			if err != nil {
				return err
			}
			if !ready {
				break
			}
			if !inForeground(fd) {
				return errUpdatePane
			}
			n, err := syscall.Read(fd, line[used:])
			if err == syscall.EINTR || err == syscall.EAGAIN {
				continue
			}
			if err != nil || n == 0 {
				return err
			}
			used += n
			if line[used-1] == '\n' {
				word := strings.TrimSuffix(string(line[:used-1]), "\r")
				yes = len(word) == 3 && strings.EqualFold(word, "yes")
				return nil
			}
		}
		// Do not leave a partial or overlong answer for the shell.
		return flushInput(fd)
	})
	return yes, err
}
