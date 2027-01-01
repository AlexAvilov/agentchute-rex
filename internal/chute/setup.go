package chute

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
		a.warnClaude(dir)
		s := store{home: a.Home, warn: a.Err}
		if err := s.loadTeams(true); err != nil {
			return err
		}
		program, err := os.Executable()
		if err != nil {
			return err
		}
		config := filepath.Join(a.Home, "rex.lua")
		wake := wakeLine(program)
		changed := false
		var old []byte
		if info, err := os.Lstat(config); err == nil && info.Mode().IsRegular() {
			old, err = os.ReadFile(config)
			if err != nil {
				return err
			}
			for line := range strings.SplitSeq(string(old), "\n") {
				if strings.HasPrefix(line, wakePrefix) && strings.HasSuffix(line, wakeSuffix) {
					changed = line != wake
				}
			}
		}
		next := renderConfig(program, a.Rules)
		// Rex has to load a changed file. Remember that before writing it,
		// so a kill between the two costs a needless reminder, not a lost one.
		if !bytes.Equal(old, next) {
			if err := markReload(a.Home); err != nil {
				return err
			}
		}
		if err := replace(config, next, 0600); err != nil {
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

// A line that holds only classic's opening marker. Text that merely quotes
// the marker, such as a note about it, does not count.
var oldBlock = regexp.MustCompile(`(?m)^[ \t]*<!-- agentchute-enrollment v[0-9]+ begin -->[ \t\r]*$`)

// readRules returns the first megabyte of an instruction file, following
// links. ok is false when there is no plain file to read.
func readRules(path string) (text string, ok bool) {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	file, err := os.Open(path)
	if err != nil {
		return "", true
	}
	defer file.Close()
	data, _ := io.ReadAll(io.LimitReader(file, 1<<20))
	return string(data), true
}

func (a App) warnOldRules(dir string) {
	if _, text := oldRulesWarning(dir); text != "" {
		fmt.Fprint(a.Err, text)
	}
}

// oldRulesWarning names the file that holds old AgentChute instructions for
// dir, and the warning about it. Both are empty when there is none.
func oldRulesWarning(dir string) (source, text string) {
	for ; ; dir = filepath.Dir(dir) {
		for _, name := range []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md", "CODEX.md", "GROK.md"} {
			path := filepath.Join(dir, name)
			if text, ok := readRules(path); ok && oldBlock.MatchString(text) {
				return path, fmt.Sprintf("Warning: old AgentChute instructions in %q use the same wake line and may check the wrong inbox. Take them out of that folder with: agentchute remove --control-repo FOLDER (needs AgentChute 1.9.3 or newer)\n", path)
			}
		}
		if dir == filepath.Dir(dir) {
			return "", ""
		}
	}
}

// fence describes a line that opens or closes a fenced code example: its
// character, how many of them, and whether nothing else follows.
func fence(line string) (char byte, n int, bare bool) {
	trim := strings.TrimLeft(line, " ")
	if trim == "" || (trim[0] != '`' && trim[0] != '~') {
		return 0, 0, false
	}
	for n < len(trim) && trim[n] == trim[0] {
		n++
	}
	return trim[0], n, strings.TrimSpace(trim[n:]) == ""
}

// dropCode blanks inline code such as `@AGENTS.md`: a run of backticks up to
// the next run of the same length.
func dropCode(line string) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			b.WriteByte(line[i])
			i++
			continue
		}
		n := 0
		for i+n < len(line) && line[i+n] == '`' {
			n++
		}
		end := -1
		for j := i + n; j < len(line); {
			if line[j] != '`' {
				j++
				continue
			}
			m := 0
			for j+m < len(line) && line[j+m] == '`' {
				m++
			}
			if m == n {
				end = j + m
				break
			}
			j += m
		}
		if end < 0 {
			b.WriteString(line[i : i+n])
			i += n
			continue
		}
		b.WriteByte(' ')
		i = end
	}
	return b.String()
}

// words splits a line at blanks, keeping a backslash-escaped space inside
// the word, as in @my\ team/AGENTS.md.
func words(line string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '\\' && i+1 < len(line) && line[i+1] == ' ':
			b.WriteByte(' ')
			i++
		case c == ' ' || c == '\t' || c == '\r':
			flush()
		default:
			b.WriteByte(c)
		}
	}
	flush()
	return out
}

// imports reports whether text, the content of file, has an import such as
// @AGENTS.md that points at target. Imports are relative to the file that
// holds them, and one inside code, fenced or inline, is not an import.
func imports(file, text string, target os.FileInfo) bool {
	var open byte
	width := 0
	for line := range strings.SplitSeq(text, "\n") {
		char, n, bare := fence(line)
		if open != 0 {
			if char == open && n >= width && bare {
				open = 0
			}
			continue
		}
		// A backtick fence cannot have a backtick later on its opening line.
		if n >= 3 && (char == '~' || !strings.Contains(strings.TrimLeft(line, " ")[n:], "`")) {
			open, width = char, n
			continue
		}
		for _, word := range words(dropCode(line)) {
			path, found := strings.CutPrefix(word, "@")
			if !found || path == "" || strings.HasPrefix(path, "~") {
				continue
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(filepath.Dir(file), path)
			}
			if info, err := os.Stat(path); err == nil && os.SameFile(info, target) {
				return true
			}
		}
	}
	return false
}

// Claude Code reads AGENTS.md by itself only when no CLAUDE.md,
// .claude/CLAUDE.md or CLAUDE.local.md exists in the folder or a folder above
// it. When one does, Claude reads those instead, so one of them must bring in
// this folder's AGENTS.md or Claude never sees the wake instructions. This
// looks one import deep and cannot see Claude's settings, so it says "may".
func (a App) warnClaude(dir string) {
	if _, text := claudeWarning(dir); text != "" {
		fmt.Fprint(a.Err, text)
	}
}

// claudeWarning names the Claude file that hides dir's AGENTS.md, and the
// warning about it. Both are empty when there is none.
func claudeWarning(dir string) (source, text string) {
	target, err := os.Stat(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		return "", ""
	}
	var home os.FileInfo
	if path, err := os.UserHomeDir(); err == nil {
		home, _ = os.Stat(path)
	}
	seen := ""
	// Claude Code does not look in the filesystem root.
	for at := dir; at != filepath.Dir(at); at = filepath.Dir(at) {
		names := []string{"CLAUDE.md", filepath.Join(".claude", "CLAUDE.md"), "CLAUDE.local.md"}
		if info, err := os.Stat(at); err == nil && home != nil && os.SameFile(info, home) {
			// ~/.claude/CLAUDE.md is the user's own file and hides nothing.
			names = []string{"CLAUDE.md", "CLAUDE.local.md"}
		}
		for _, name := range names {
			path := filepath.Join(at, name)
			text, ok := readRules(path)
			if !ok {
				continue
			}
			if info, err := os.Stat(path); err == nil && os.SameFile(info, target) {
				return "", ""
			}
			if imports(path, text, target) {
				return "", ""
			}
			if seen == "" {
				seen = path
			}
		}
	}
	if seen == "" {
		return "", ""
	}
	return seen, fmt.Sprintf("Warning: Claude Code reads %q and may skip this folder's AGENTS.md. For a sure setup, put the line @AGENTS.md in %q.\n", seen, filepath.Join(dir, "CLAUDE.md"))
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

	text, changed, err := renderBlock(text, a.Instructions, true)
	if errors.Is(err, errBrokenBlock) {
		return "", fmt.Errorf("%s has broken or duplicate AgentChute markers", path)
	}
	if err != nil {
		return "", err
	}
	if !changed {
		return "Checked", nil
	}
	return "Updated", replace(path, []byte(text), mode)
}

var (
	errNoBlock     = errors.New("no AgentChute block")
	errBrokenBlock = errors.New("broken or duplicate AgentChute markers")
)

// renderBlock returns the text of an AGENTS.md with the instruction block
// of this program in it, and whether that differs from prior. It keeps the
// file's line endings and everything around the block. With allowInsert a
// file without a block gets one at its end; without, that is errNoBlock.
func renderBlock(prior, instructions string, allowInsert bool) (text string, changed bool, err error) {
	newline := "\n"
	if strings.Contains(prior, "\r\n") {
		newline = "\r\n"
	}
	block := strings.ReplaceAll(strings.TrimSpace(instructions), "\r\n", "\n")
	if !strings.HasPrefix(block, begin+"\n") || !strings.HasSuffix(block, "\n"+end) {
		return "", false, fmt.Errorf("missing AgentChute markers in enrollment text")
	}
	block = strings.ReplaceAll(block, "\n", newline)
	start, finish := strings.Index(prior, begin), strings.Index(prior, end)
	switch {
	case start == -1 && finish == -1:
		if !allowInsert {
			return "", false, errNoBlock
		}
		if prior != "" && !strings.HasSuffix(prior, "\n") {
			prior += newline
		}
		return prior + block + newline, true, nil
	case start >= 0 && finish > start && strings.Count(prior, begin) == 1 && strings.Count(prior, end) == 1:
		finish += len(end)
		if prior[start:finish] == block {
			return prior, false, nil
		}
		return prior[:start] + block + prior[finish:], true, nil
	default:
		return "", false, errBrokenBlock
	}
}
