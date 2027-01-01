package chute

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AlexAvilov/agentchute-rex/internal/release"
	"github.com/AlexAvilov/agentchute-rex/wake"
)

const (
	reloadAdvice  = "Run: rex config reload  (Rex loads the new rules for reopening agents)"
	offlineAdvice = "To refresh this machine without it: run agentchute-rex init in each team folder, then rex config reload."
)

func releaseError(err error) error {
	if errors.Is(err, release.ErrUnreachable) {
		return errors.New("Cannot reach GitHub. " + offlineAdvice)
	}
	return err
}

func showSkipped(w io.Writer, skip skippedTeam) {
	fmt.Fprintf(w, "Skipped %q: %s\n", skip.Path, skip.Reason)
}

func (a App) upToDate(skipped []skippedTeam, reload bool) {
	fmt.Fprintf(a.Out, "Already up to date (%s).\n", a.Version)
	for _, skip := range skipped {
		if !skip.OldBlock {
			continue
		}
		if !strings.Contains(skip.Reason, "AGENTS.md") {
			skip.Reason += " (its AGENTS.md still has AgentChute instructions that were not updated)"
		}
		showSkipped(a.Out, skip)
	}
	if reload {
		fmt.Fprintln(a.Out, reloadAdvice)
	}
}

func (a App) updatePlan(target string, latest release.Release, inv inventory, install bool) (string, string) {
	var b strings.Builder
	question := "Type yes to finish updating local files: "
	if install {
		fmt.Fprintf(&b, "%s → %s\nReplace %q\n", a.Version, latest.Tag, target)
		question = "Type yes to update: "
	} else {
		fmt.Fprintf(&b, "Finish updating local files for %s (%q).\n", a.Version, target)
	}
	if latest.Owner != "AlexAvilov" || latest.Repo != "agentchute-rex" {
		fmt.Fprintf(&b, "GitHub has moved the repository to %s/%s.\n", latest.Owner, latest.Repo)
	}
	if inv.Approved.Config.Exists {
		fmt.Fprintf(&b, "Refresh %q\n", filepath.Join(a.Home, "rex.lua"))
	}
	for _, team := range inv.Approved.Teams {
		fmt.Fprintf(&b, "Refresh team folder %q\n", team.Path)
	}
	for _, skip := range inv.Skipped {
		showSkipped(&b, skip)
	}
	return b.String(), question
}

func (a App) reportUpdate(h handoff, replaced bool, result fileResult, paired hosts, state wake.HandoverState, reload bool) {
	if replaced && len(result.Failures) == 0 {
		fmt.Fprintf(a.Out, "Updated agentchute-rex to %s.\n", a.Version)
	}
	for _, skip := range result.Skipped {
		showSkipped(a.Out, skip)
	}
	folders := "team folders"
	if result.Updated == 1 {
		folders = "team folder"
	}
	end := "."
	if n := h.Skipped + len(result.Skipped); n > 0 {
		end = fmt.Sprintf(" (%d skipped, shown above)", n)
	}
	fmt.Fprintf(a.Out, "Updated %d %s%s\n", result.Updated, folders, end)
	if result.ConfigOK {
		switch state {
		case wake.Pending:
			fmt.Fprintln(a.Out, "The new wake program has not taken over yet. See ~/.agentchute-rex/wake.log; rex config reload also starts it.")
		case wake.Absent:
			fmt.Fprintln(a.Out, "No wake program is running; rex config reload starts it.")
		}
		if reload {
			fmt.Fprintln(a.Out, reloadAdvice)
		}
	}
	if result.Changed > 0 {
		fmt.Fprintln(a.Out, "Agents that are running keep their old instructions until they are restarted.")
	}
	if len(paired) > 0 {
		names := slices.Sorted(maps.Keys(paired))
		for i, name := range names {
			names[i] = strconv.Quote(name)
		}
		if len(names) == 1 {
			fmt.Fprintf(a.Out, "Remote host %s keeps its own copy and instructions. List its folders", names[0])
		} else {
			fmt.Fprintf(a.Out, "Remote hosts %s keep their own copy and instructions. List their folders", strings.Join(names, ", "))
		}
		fmt.Fprintln(a.Out, " with agentchute-rex remote. Repeat agentchute-rex remote HOST PANE for each folder (--program FILE for another system or processor).")
	}
}

var plainUpdatePath = regexp.MustCompile(`^[-a-zA-Z0-9_./+]+$`)

// Quote printable paths for fish, zsh and bash. For an apostrophe or
// backslash, leave the quotes, escape that character, then reopen them.
func retryPath(target string) string {
	if plainUpdatePath.MatchString(target) {
		return target
	}
	if utf8.ValidString(target) && strings.IndexFunc(target, func(r rune) bool { return !strconv.IsPrint(r) }) < 0 {
		return "'" + strings.NewReplacer("'", "'\\''", "\\", "'\\\\'").Replace(target) + "'"
	}
	// Never write a terminal control character literally.
	s := strconv.Quote(target)
	return "$'" + strings.ReplaceAll(s[1:len(s)-1], "'", "\\'") + "'"
}

// The retry command must name this very copy, even when PATH finds another.
func updateFailure(version, target string, replaced bool, err error) error {
	target = retryPath(target)
	retry := "Run " + target + " update again to finish"
	if !replaced {
		return fmt.Errorf("Updating the team files failed: %w\n%s", err, retry)
	}
	return fmt.Errorf("Updated agentchute-rex to %s, but updating the team files failed: %w\n%s\nWithout GitHub, run agentchute-rex init in each team folder, then rex config reload.", version, err, retry)
}
