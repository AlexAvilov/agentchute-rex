package chute

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const (
	folder = ".agentchute-rex"
	begin  = "<!-- agentchute-rex begin -->"
	end    = "<!-- agentchute-rex end -->"
)

func (a App) setup(dir string) error {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	root := filepath.Join(dir, folder)
	path := filepath.Join(dir, "AGENTS.md")
	var action string
	if err := locked(a.Home, func() error {
		var away awayList
		if err := load(filepath.Join(a.Home, "away.json"), &away); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := disjoint(dir, away.Dirs); err != nil {
			return err
		}
		if err := ensureDir(root); err != nil {
			return err
		}
		ignore := filepath.Join(root, ".gitignore")
		if _, err := os.Lstat(ignore); os.IsNotExist(err) {
			if err := replace(ignore, []byte("*\n"), 0600); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		action, err = a.writeBlock(dir)
		if err != nil {
			return err
		}
		s := store{home: a.Home, warn: a.Err}
		if err := s.loadTeams(true); err != nil {
			return err
		}
		program, err := os.Executable()
		if err != nil {
			return err
		}
		config := filepath.Join(a.Home, "rex.lua")
		wake := fmt.Sprintf("rex.exec({ %s, \"wake\" })", luaString(program))
		changed := false
		if info, err := os.Lstat(config); err == nil && info.Mode().IsRegular() {
			old, err := os.ReadFile(config)
			if err != nil {
				return err
			}
			for line := range strings.SplitSeq(string(old), "\n") {
				if strings.HasPrefix(line, "rex.exec({ ") && strings.HasSuffix(line, `, "wake" })`) {
					changed = line != wake
				}
			}
		}
		if err := replace(config, []byte(wake+"\n"+a.Rules+"\n"), 0600); err != nil {
			return err
		}
		if changed {
			fmt.Fprintf(a.Out, "Updated the wake program in %q to %q.\n", config, program)
		}
		if s.enrolled(dir) == "" {
			// The full path is part of both mail addresses. A copied or
			// moved mailbox cannot safely be rebound to a different team.
			if info, err := os.Lstat(filepath.Join(root, "mail")); err == nil && info.IsDir() {
				fmt.Fprintln(a.Err, "Warning: existing mail belongs to its original team path. If this folder moved, restore its original path to read that mail.")
			}
			s.teams = append(s.teams, dir)
			slices.Sort(s.teams)
			return save(filepath.Join(a.Home, "teams.json"), s.teams)
		}
		return nil
	}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.Out, "Team folder %q ready. %s %q.\n", root, action, path)
	return err
}

// Lua accepts three-digit decimal byte escapes, but not Go's \u and \U escapes.
func luaString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < ' ' || c > '~' || c == '"' || c == '\\' {
			fmt.Fprintf(&b, "\\%03d", c)
		} else {
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (a App) warnOldRules(dir string) {
	for ; ; dir = filepath.Dir(dir) {
		for _, name := range []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md"} {
			path := filepath.Join(dir, name)
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
				continue
			}
			if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), "<!-- agentchute-enrollment") {
				fmt.Fprintf(a.Err, "Warning: old AgentChute instructions in %q use the same wake line and may check the wrong inbox. Take them out with: agentchute remove --control-repo %q (needs AgentChute 1.9.3 or newer)\n", path, dir)
				return
			}
		}
		if dir == filepath.Dir(dir) {
			return
		}
	}
}

func checkTeam(root string) error {
	if err := checkTeamDir(root); err != nil {
		return err
	}
	for _, dir := range []string{"team", "mail"} {
		if err := checkTeamDir(filepath.Join(root, dir)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func ensureDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return checkTeamDir(path)
}

func checkTeamDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%q must be a directory", path)
	}
	if info.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("refusing %q: directory is writable by others", path)
	}
	return nil
}

func privateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	// Change only the directory we opened, never the target of a symlink.
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0700 {
		return dir.Chmod(0700)
	}
	return nil
}

func replace(path string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(mode); err == nil {
		_, err = file.Write(data)
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func (a App) writeBlock(dir string) (string, error) {
	a.warnOldRules(dir)
	path := filepath.Join(dir, "AGENTS.md")
	prior, err := os.Lstat(path)
	mode := os.FileMode(0644)
	var text string
	if err == nil {
		if !prior.Mode().IsRegular() {
			return "", fmt.Errorf("%s must be a regular file", path)
		}
		mode = prior.Mode().Perm()
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		text = string(data)
	} else if !os.IsNotExist(err) {
		return "", err
	}

	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	block := strings.ReplaceAll(strings.TrimSpace(a.Instructions), "\r\n", "\n")
	if !strings.HasPrefix(block, begin+"\n") || !strings.HasSuffix(block, "\n"+end) {
		return "", fmt.Errorf("missing AgentChute markers in enrollment text")
	}
	block = strings.ReplaceAll(block, "\n", newline)
	start, finish := strings.Index(text, begin), strings.Index(text, end)
	switch {
	case start == -1 && finish == -1:
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += newline
		}
		text += block + newline
	case start >= 0 && finish > start && strings.Count(text, begin) == 1 && strings.Count(text, end) == 1:
		finish += len(end)
		if text[start:finish] == block {
			return "Checked", nil
		}
		text = text[:start] + block + text[finish:]
	default:
		return "", fmt.Errorf("%s has broken or duplicate AgentChute markers", path)
	}
	return "Updated", replace(path, []byte(text), mode)
}
