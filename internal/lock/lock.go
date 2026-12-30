// Package lock checks for a running link or wake script.
package lock

import (
	"errors"
	"os"
	"syscall"
)

// Held reports an exclusive holder. Readers never impersonate a running
// service. A concurrent start must retry if only a reader held the lock.
func Held(path string) (bool, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}
