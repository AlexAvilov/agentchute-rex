package chute

import (
	"syscall"
	"unsafe"
)

func terminalInput() bool {
	if ttyIoctl(0, syscall.TCGETS, unsafe.Pointer(new(syscall.Termios))) != nil {
		return false
	}
	// The master of a PTY can return the slave's foreground group and
	// attributes. Only a master answers TIOCGPTN.
	return ttyIoctl(0, syscall.TIOCGPTN, unsafe.Pointer(new(uint32))) == syscall.ENOTTY
}

func flushInput(fd int) error {
	const tcflsh = 0x540b // Linux asm-generic/ioctls.h, missing from syscall on amd64
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), tcflsh, syscall.TCIFLUSH)
	if errno != 0 {
		return errno
	}
	return nil
}

func selectTTY(n int, in, out *syscall.FdSet, tv *syscall.Timeval) error {
	_, err := syscall.Select(n, in, out, nil, tv)
	return err
}
