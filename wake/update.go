package wake

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/AlexAvilov/agentchute-rex/internal/lock"
)

// IsWaiter distinguishes the background half of a replacement from a
// top-level wake. Only the latter should also start links.
func IsWaiter() bool {
	return strings.TrimSpace(os.Getenv(waiterID)) != ""
}

// FromConfig is the best indication we have that Rex loaded the wake line.
func FromConfig() bool { return !IsWaiter() && rexParent() != "" }

// Inspect compares the running script's file to this build. It can also
// inspect a host's local link folder without contacting the host.
func Inspect(home string) (running, differs bool, err error) {
	held, err := lock.Held(filepath.Join(home, "wake.lock"))
	if err != nil || !held {
		return false, false, err
	}
	path := filepath.Join(home, "wake.lua")
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return true, true, nil
	}
	if err != nil {
		return true, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return true, false, err
	}
	if !info.Mode().IsRegular() {
		return true, false, fmt.Errorf("%q is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(len(script))+1))
	return true, err == nil && !bytes.Equal(data, script), err
}

type HandoverState uint8

const (
	Absent HandoverState = iota
	TakenOver
	Pending
)

// ErrWaiting means a background waiter started but we stopped waiting for
// its answer. The waiter can still finish without us.
var ErrWaiting = errors.New("the new wake script waits for the one before to end")

// Handover replaces only a local script that already runs. Cancellation
// stops the foreground wait. A waiter already started can still take over.
func Handover(ctx context.Context, home, program string) (HandoverState, error) {
	path := filepath.Join(home, "wake.lock")
	if held, err := lock.Held(path); err != nil || !held {
		return Absent, err
	}
	rex, err := FindRex()
	if err != nil {
		return Pending, err
	}
	s := start{home: home, rex: rex, id: "t" + rand.Text()}
	if held, err := lock.Held(path); err != nil || !held {
		return Absent, err
	}
	if err := s.replace(ctx, program, nil, false); err != nil {
		return Pending, err
	}
	return TakenOver, nil
}

// A replacement started from Rex's config must return before Rex can
// answer the script. Only interactive replacements wait for that answer.
func (s start) replace(ctx context.Context, program string, args []string, fromConfig bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.background(program, args); err != nil || fromConfig {
		return err
	}
	limit := time.NewTimer(10 * time.Second)
	defer limit.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for !s.watching(s.id) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrWaiting, ctx.Err())
		case <-limit.C:
			return fmt.Errorf("%w, see %s", ErrWaiting, s.file("wake.log"))
		case <-poll.C:
		}
	}
	return nil
}
