package chute

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// What update may refresh on this machine: the instruction block of team
// folders that are already enrolled and whole, and an existing rex.lua.
// Nothing here enrolls a folder, recreates state or repairs the team list.

// approvedTeam is a team folder the person was shown, with the identity of
// the folder itself. AGENTS.md gets a new identity on every save, the folder
// does not.
type approvedTeam struct {
	Path string `json:"path"`
	Dev  uint64 `json:"dev"`
	Ino  uint64 `json:"ino"`
}

// homeRef is the home folder the plan was made for: whether there was one,
// and its identity.
type homeRef struct {
	Exists bool   `json:"exists"`
	Dev    uint64 `json:"dev"`
	Ino    uint64 `json:"ino"`
}

// approvedFiles is the list that travels from update to refresh. Its JSON
// form is fixed: a later release must still read what an earlier one wrote.
type approvedFiles struct {
	Home   homeRef        `json:"home"`
	Teams  []approvedTeam `json:"teams"`
	Config configRef      `json:"config"`
}

// skippedTeam is a listed folder that is left alone, and why. OldBlock says
// that it still has an instruction block that differs from ours, so nobody
// may call it up to date.
type skippedTeam struct {
	Path, Reason string
	OldBlock     bool
}

type inventory struct {
	Approved                approvedFiles
	Skipped                 []skippedTeam
	BlocksDirty, RulesDirty bool
}

// fileResult is what refreshFiles did. Updated counts the folders that are
// in step now, Changed those whose block was rewritten. ConfigOK means the
// approved rex.lua passed its check and holds our text now, rewritten or not.
type fileResult struct {
	Updated, Changed int
	Skipped          []skippedTeam
	ConfigOK         bool
	Failures         []error
}

const maxAgentsFile = 16 << 20

// teamLook is one look at a team folder, bound to the folder that was opened
// and not to its path, so a folder put in its place later is not written.
type teamLook struct {
	root     *os.Root
	dev, ino uint64
	reason   string // why the folder is skipped, or empty
	oldBlock bool
	mode     os.FileMode
	next     string // AGENTS.md with our block
	dirty    bool   // the block there differs from ours
}

func (l *teamLook) close() {
	if l.root != nil {
		l.root.Close()
	}
}

// lookTeam decides whether a listed folder may be refreshed. It creates and
// changes nothing.
func (a App) lookTeam(path string) (look teamLook) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		look.reason = "not a full path"
		return
	}
	real, err := filepath.EvalSymlinks(path)
	switch {
	case os.IsNotExist(err):
		look.reason = "folder is gone"
		return
	case err != nil:
		look.reason = "cannot read the folder: " + reason(err)
		return
	case real != path:
		look.reason = "folder was moved or replaced by a link"
		return
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		look.reason = "cannot open the folder: " + reason(err)
		return
	}
	look.root = root
	info, err := root.Stat(".")
	st, ok := sysStat(info)
	if err != nil || !ok || !info.IsDir() {
		look.reason = "cannot read the folder"
		return
	}
	look.dev, look.ino = st.dev, st.ino

	look.reason = look.readBlock(a.Instructions)
	if state := stateReason(root); state != "" {
		look.reason = state
	}
	return
}

// readBlock reads AGENTS.md and works out the text with our block. It
// returns why the block cannot be refreshed, or the empty string.
func (l *teamLook) readBlock(instructions string) string {
	data, info, err := readPlainIn(l.root, "AGENTS.md", maxAgentsFile)
	switch {
	case os.IsNotExist(err):
		return "no AGENTS.md"
	case errors.Is(err, errNotPlain):
		return "AGENTS.md is not a plain file"
	case errors.Is(err, errTooLarge):
		return "AGENTS.md is too large"
	case err != nil:
		return "cannot read AGENTS.md: " + reason(err)
	}
	next, dirty, err := renderBlock(string(data), instructions, false)
	switch {
	case errors.Is(err, errNoBlock):
		return "no AgentChute block in AGENTS.md"
	case errors.Is(err, errBrokenBlock):
		// Some block is there and it is not ours.
		l.oldBlock = true
		return "broken AgentChute block in AGENTS.md"
	case err != nil:
		return reason(err)
	}
	l.mode, l.next, l.dirty, l.oldBlock = info.Mode().Perm(), next, dirty, dirty
	return ""
}

// stateReason is checkTeam for an open folder: the team's private state must
// be there and must not be writable by others.
func stateReason(root *os.Root) string {
	for i, name := range []string{folder, filepath.Join(folder, "team"), filepath.Join(folder, "mail")} {
		info, err := root.Lstat(name)
		switch {
		case os.IsNotExist(err) && i == 0:
			return folder + " removed"
		case os.IsNotExist(err):
			continue
		case err != nil:
			return "cannot read " + name + ": " + reason(err)
		case !info.IsDir():
			return name + " is not a folder"
		case info.Mode().Perm()&0022 != 0:
			return name + " is writable by others"
		}
	}
	return ""
}

// install replaces AGENTS.md whole, in the folder that was looked at.
func (l *teamLook) install() error {
	return replaceIn(l.root, "AGENTS.md", []byte(l.next), l.mode)
}

type fileID struct{ dev, ino uint64 }

func sysStat(info os.FileInfo) (fileID, bool) {
	if info == nil {
		return fileID{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{uint64(st.Dev), uint64(st.Ino)}, true
}

// reason is an error without the path in front, for a line that names the
// folder already.
func reason(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return err.Error()
}

// inventoryForUpdate looks at everything update may refresh and changes
// nothing. No home folder is nothing to refresh, and none is made. target is
// the running program with links resolved.
func (a App) inventoryForUpdate(target string) (inventory, error) {
	var inv inventory
	home, err := openHome(a.Home)
	if os.IsNotExist(err) {
		return inv, nil
	}
	if err != nil {
		return inv, err
	}
	defer home.close()
	inv.Approved.Home = homeRef{true, home.id.dev, home.id.ino}
	config, now, err := home.config(target)
	if err != nil {
		return inv, err
	}
	inv.Approved.Config = config
	inv.RulesDirty = config.Exists && !bytes.Equal(now, renderConfig(config.Program, a.Rules))
	teams, err := home.teams()
	if err != nil {
		return inv, err
	}
	for _, path := range teams {
		look := a.lookTeam(path)
		if look.reason != "" {
			inv.Skipped = append(inv.Skipped, skippedTeam{path, look.reason, look.oldBlock})
		} else {
			inv.Approved.Teams = append(inv.Approved.Teams, approvedTeam{path, look.dev, look.ino})
			inv.BlocksDirty = inv.BlocksDirty || look.dirty
		}
		look.close()
	}
	return inv, nil
}

// refreshFiles writes what was approved and nothing else. It works in the
// home folder the plan was made for, by identity, and only through one open
// handle of it. Under the store lock it reads the team list again, takes a
// folder only when it is both in that list and in the approved one, still
// passes lookTeam and is still the same folder, and rewrites rex.lua only
// when it still says what was approved. A failure in one folder is noted and
// the rest goes on. A folder that cannot be written is a failure, not a skip.
//
// hostWakeDirty says that a running wake script for a remote host differs
// from ours. Only a start from Rex's config replaces those, so the reload
// reminder is left for it.
//
// The returned error is for a failure that stops everything before any
// write, such as a damaged team list. Everything else is in the result.
func (a App) refreshFiles(target string, approved approvedFiles, hostWakeDirty bool) (fileResult, error) {
	var res fileResult
	config := filepath.Join(a.Home, "rex.lua")
	home, err := openHome(a.Home)
	if os.IsNotExist(err) {
		if approved.Home.Exists {
			res.Failures = append(res.Failures, fmt.Errorf("%q is gone, nothing was refreshed", a.Home))
		}
		return res, nil
	}
	if err != nil {
		return res, err
	}
	defer home.close()
	if !approved.Home.Exists {
		// Nothing in this folder was shown to the person, so nothing is
		// written there.
		if now, _, err := home.config(target); err != nil || now.Exists {
			res.Failures = append(res.Failures, fmt.Errorf("%q changed after the plan was shown and was left alone", config))
		}
		return res, nil
	}
	if home.id != (fileID{approved.Home.Dev, approved.Home.Ino}) {
		res.Failures = append(res.Failures, fmt.Errorf("%q is not the folder the plan was made for, nothing was refreshed", a.Home))
		return res, nil
	}
	warned := map[string]bool{}
	warn := func(kind, source, text string) {
		if source != "" && !warned[kind+source] {
			warned[kind+source] = true
			fmt.Fprint(a.Err, text)
		}
	}
	err = home.locked(lockWait, func() error {
		listed, err := home.teams()
		if err != nil {
			return err
		}
		for _, team := range approved.Teams {
			if !slices.Contains(listed, team.Path) {
				res.Skipped = append(res.Skipped, skippedTeam{Path: team.Path, Reason: "no longer in the team list"})
				continue
			}
			look := a.lookTeam(team.Path)
			switch {
			case look.reason != "":
				res.Skipped = append(res.Skipped, skippedTeam{team.Path, look.reason, look.oldBlock})
			case look.dev != team.Dev || look.ino != team.Ino:
				res.Skipped = append(res.Skipped, skippedTeam{team.Path, "another folder took its place", look.oldBlock})
			default:
				source, text := oldRulesWarning(team.Path)
				warn("old", source, text)
				source, text = claudeWarning(team.Path)
				warn("claude", source, text)
				if look.dirty {
					if err := look.install(); err != nil {
						res.Failures = append(res.Failures, fmt.Errorf("%q: cannot write AGENTS.md: %s", team.Path, reason(err)))
						look.close()
						continue
					}
					res.Changed++
				}
				res.Updated++
			}
			look.close()
		}

		now, old, err := home.config(target)
		switch {
		case err != nil:
			res.Failures = append(res.Failures, err)
		case now != approved.Config:
			res.Failures = append(res.Failures, fmt.Errorf("%q changed after the plan was shown and was left alone", config))
		case now.Exists:
			next := renderConfig(now.Program, a.Rules)
			changed := !bytes.Equal(old, next)
			if changed || hostWakeDirty {
				// The reminder first. Without it the changed rules are not published.
				if err := home.markReload(); err != nil {
					res.Failures = append(res.Failures, fmt.Errorf("%q: %s", filepath.Join(a.Home, reloadMarker), reason(err)))
					break
				}
			}
			if changed {
				if err := replaceIn(home.root, "rex.lua", next, 0600); err != nil {
					res.Failures = append(res.Failures, fmt.Errorf("%q: %s", config, reason(err)))
					break
				}
			}
			res.ConfigOK = true
		}
		return nil
	})
	return res, err
}
