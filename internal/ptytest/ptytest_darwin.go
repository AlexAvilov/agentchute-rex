package ptytest

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"
)

func unlock(master *os.File) (string, error) {
	if err := ioctl(master, syscall.TIOCPTYGRANT, nil); err != nil {
		return "", err
	}
	if err := ioctl(master, syscall.TIOCPTYUNLK, nil); err != nil {
		return "", err
	}
	var name [128]byte // the size is part of TIOCPTYGNAME
	if err := ioctl(master, syscall.TIOCPTYGNAME, unsafe.Pointer(&name)); err != nil {
		return "", err
	}
	text, _, _ := bytes.Cut(name[:], []byte{0})
	return string(text), nil
}
