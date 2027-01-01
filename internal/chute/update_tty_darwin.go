package chute

import (
	"syscall"
	"unsafe"
)

func terminalInput() bool {
	if ttyIoctl(0, syscall.TIOCGETA, unsafe.Pointer(new(syscall.Termios))) != nil {
		return false
	}
	// A master can report the foreground group of its own slave too.
	// Only the master can ask for the slave's name.
	return ttyIoctl(0, syscall.TIOCPTYGNAME, unsafe.Pointer(new([128]byte))) == syscall.ENOTTY
}

func flushInput(fd int) error {
	what := int32(syscall.TCIFLUSH)
	return ttyIoctl(fd, syscall.TIOCFLUSH, unsafe.Pointer(&what))
}

func selectTTY(n int, in, out *syscall.FdSet, tv *syscall.Timeval) error {
	return syscall.Select(n, in, out, nil, tv)
}
