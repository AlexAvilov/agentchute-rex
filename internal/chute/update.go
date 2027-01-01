package chute

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/AlexAvilov/agentchute-rex/internal/release"
	"github.com/AlexAvilov/agentchute-rex/wake"
)

func (a App) runUpdate(cmd string, args []string) error {
	for _, key := range []string{"OSC7577_TOKEN", "AGENTCHUTE_REX_SERVER", "AGENTCHUTE_REX_WAITER", "AGENTCHUTE_REX_BASE_URL", "AGENTCHUTE_REX_VERSION"} {
		os.Unsetenv(key)
	}
	if cmd == "update" {
		os.Unsetenv(updateFDs)
	}
	if len(args) != 0 {
		return errors.New("usage: agentchute-rex update")
	}
	if cmd == "refresh" {
		return a.resumeUpdate()
	}
	return a.update(context.Background(), release.GitHub())
}

func (a App) update(ctx context.Context, src release.Source) error {
	if _, err := release.Compare(a.Version, a.Version); err != nil {
		return errors.New("This copy was built from source. Update it by building again.")
	}
	if err := checkPerson(); err != nil {
		return err
	}
	target, err := installedPath()
	if err != nil {
		return err
	}
	// Keep the old file open so its identity cannot be reused during a download.
	old, err := os.OpenFile(target, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer old.Close()
	before, err := old.Stat()
	if err != nil {
		return err
	}
	if err := checkProgram(target, before); err != nil {
		return err
	}
	config, err := a.configForUpdate(target)
	if err != nil {
		return err
	}
	lock, err := lockTarget(target)
	if err != nil {
		return err
	}
	defer lock.Close()

	latest, err := src.Latest(ctx)
	if err != nil {
		return releaseError(err)
	}
	order, err := release.Compare(latest.Tag, a.Version)
	if err != nil {
		return err
	}
	inv, err := a.inventoryForUpdate(target)
	if err != nil {
		return err
	}
	if inv.Approved.Config != config {
		return errConfigChanged
	}
	_, hostDirty, err := a.updateHosts(config.Exists)
	if err != nil {
		return err
	}
	var wakeDirty, pending bool
	if config.Exists {
		if _, wakeDirty, err = wake.Inspect(a.Home); err != nil {
			return err
		}
		if pending, err = reloadPending(a.Home); err != nil {
			return err
		}
	}
	install := order > 0
	if !install && !inv.BlocksDirty && !inv.RulesDirty && !wakeDirty {
		a.upToDate(inv.Skipped, pending || hostDirty)
		return nil
	}
	plan, question := a.updatePlan(target, latest, inv, install)
	yes, err := askUpdate(plan, question, 2*time.Minute)
	if err != nil {
		return err
	}
	if !yes {
		return nil
	}
	h := handoff{Format: 1, From: a.Version, Target: target, Files: inv.Approved, Skipped: len(inv.Skipped)}
	if err := checkFolder(lock, target); err != nil {
		return err
	}
	if err := checkProgram(target, before); err != nil {
		return err
	}
	if !install {
		return a.finishUpdate(h, false)
	}

	stage, err := src.Stage(ctx, latest, target, before.Mode())
	if err != nil {
		return releaseError(err)
	}
	defer func() {
		if info, err := os.Lstat(stage.Path); err == nil && os.SameFile(stage.Info, info) {
			os.Remove(stage.Path)
		}
	}()
	if err := checkPerson(); err != nil {
		return err
	}
	now, err := a.configForUpdate(target)
	if err != nil {
		return err
	}
	if now != config {
		return errConfigChanged
	}
	// A link used to start this copy must still name the saved target.
	if current, err := installedPath(); err != nil || current != target {
		return fmt.Errorf("the path to %q changed", target)
	}
	return replaceAndExec(lock, stage, h, a.Out, before, latest.Tag)
}

var errConfigChanged = errors.New("rex.lua changed during the update. Run agentchute-rex update again.")

// This is the first code of the new release to handle the list. No child
// may inherit it or keep the program folder locked after refresh exits.
func (a App) resumeUpdate() error {
	lock, list, err := inheritUpdate()
	if err != nil {
		return err
	}
	defer lock.Close()
	defer list.Close()
	target, err := installedPath()
	if err != nil {
		return err
	}
	if _, err := release.Compare(a.Version, a.Version); err != nil {
		return errUpdateList
	}
	if err := checkInheritedLock(lock, target); err != nil {
		return err
	}
	// Only the inherited lock is evidence that update replaced the program.
	fail := func(err error) error { return updateFailure(a.Version, target, true, err) }
	h, err := readUpdateList(list, target)
	if err != nil {
		return fail(err)
	}
	list.Close()
	if err := checkPerson(); err != nil {
		return fail(err)
	}
	return a.finishUpdate(h, true)
}

// Only the local files describe a host here. No link is started or host contacted.
func (a App) updateHosts(configured bool) (hosts, bool, error) {
	paired, err := readHosts(a.Home)
	if err != nil || !configured {
		return paired, false, err
	}
	// Check every host before asking. Otherwise a stale script could hide
	// an error that refresh would only find after replacing the program.
	var dirty bool
	var firstErr error
	for _, name := range slices.Sorted(maps.Keys(paired)) {
		_, differs, err := wake.Inspect(paired[name].dir(a.Home))
		dirty = dirty || differs
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return paired, dirty, firstErr
}

// Both installation and local repair end here. Keep the program folder
// locked until the report, but release the store lock before the handover.
func (a App) finishUpdate(h handoff, replaced bool) error {
	signal.Ignore(os.Interrupt, syscall.SIGHUP)
	defer signal.Reset(os.Interrupt, syscall.SIGHUP)
	paired, hostDirty, err := a.updateHosts(h.Files.Config.Exists)
	if err != nil {
		return updateFailure(a.Version, h.Target, replaced, err)
	}
	result, err := a.refreshFiles(h.Target, h.Files, hostDirty)
	if err != nil {
		return updateFailure(a.Version, h.Target, replaced, err)
	}

	// Reset alone may leave a signal ignored after exec. NotifyContext
	// catches it here and lets the waiter start with normal signal handling.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP)
	defer stop()
	var state wake.HandoverState
	var wakeErr error
	var pending bool
	if result.ConfigOK {
		if err := a.checkWakeHome(h.Files.Home); err != nil {
			result.Failures = append(result.Failures, err)
			result.ConfigOK = false
		}
	}
	if result.ConfigOK {
		state, wakeErr = wake.Handover(ctx, a.Home, h.Target)
		if errors.Is(wakeErr, wake.ErrWaiting) {
			// The wait ended, the waiter did not. The report says so once.
			wakeErr = nil
		} else if wakeErr != nil {
			state = wake.Pending
		}
		pending, err = reloadPending(a.Home)
		if err != nil {
			result.Failures = append(result.Failures, err)
		}
	}
	a.reportUpdate(h, replaced, result, paired, state, pending || hostDirty)
	if len(result.Failures) > 0 {
		return updateFailure(a.Version, h.Target, replaced, errors.Join(result.Failures...))
	}
	return wakeErr
}

// refreshFiles wrote through an open folder. The background waiter uses
// a path, so verify that it still leads to the same folder.
func (a App) checkWakeHome(ref homeRef) error {
	home, err := openHome(a.Home)
	if err != nil {
		return err
	}
	defer home.close()
	if home.id != (fileID{ref.Dev, ref.Ino}) {
		return fmt.Errorf("%q changed before the wake program could start", a.Home)
	}
	return nil
}
