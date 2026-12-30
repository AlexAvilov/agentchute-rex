package chute

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const panelWidth = 16

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var separator = regexp.MustCompile(`[^a-z0-9.]+`)
var configString = regexp.MustCompile(`^(\w+)\s*=\s*(?:"([^"\\]*)"|'([^']*)')\s*(?:#.*)?$`)

func (a *Agent) nameDefaults() {
	var dir, table, model string
	switch a.Program {
	case "antigravity":
		a.antigravityDefaults()
		return
	case "codex":
		dir, model = os.Getenv("CODEX_HOME"), "model"
	case "grok":
		table, model = "models", "default"
	default:
		return
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		dir = filepath.Join(home, "."+a.Program)
	}
	file, err := os.Open(filepath.Join(dir, "config.toml"))
	if err != nil {
		return
	}
	defer file.Close()
	// Only simple quoted settings at the Codex root or in Grok's [models] table.
	section := ""
	for lines := bufio.NewScanner(file); lines.Scan(); {
		line := strings.TrimSpace(lines.Text())
		if rest, ok := strings.CutPrefix(line, "["); ok {
			if section == table {
				break
			}
			name, _, _ := strings.Cut(rest, "]")
			section = strings.TrimSpace(name)
			continue
		}
		if section != table {
			continue
		}
		if m := configString.FindStringSubmatch(line); m != nil {
			switch m[1] {
			case model:
				a.Model = m[2] + m[3]
			case model + "_reasoning_effort":
				a.Effort = m[2] + m[3]
			}
		}
	}
}

func (a *Agent) antigravityDefaults() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	data, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
	var settings struct {
		Model        string
		Orchestrator struct{ Planner string }
	}
	if err != nil || json.Unmarshal(data, &settings) != nil {
		return
	}
	label := settings.Model
	if strings.HasPrefix(label, "Orchestrator") {
		if planner := settings.Orchestrator.Planner; planner != "" {
			label = planner
		} else if model, ok := strings.CutPrefix(label, "Orchestrator ("); ok {
			label = strings.TrimSuffix(model, ")")
		}
	}
	a.Model, a.Effort = antigravityModel(label)
}

func antigravityModel(value string) (string, string) {
	var model, effort string
	if label, ok := strings.CutSuffix(value, ")"); ok {
		model, effort, _ = strings.Cut(label, " (")
	} else if i := strings.LastIndexByte(value, '-'); i > 0 {
		model, effort = value[:i], value[i+1:]
	}
	switch strings.ToLower(effort) {
	case "none", "low", "medium", "high", "xhigh", "max":
		return model, effort
	}
	return value, ""
}

func namePart(s string) string {
	return strings.Trim(separator.ReplaceAllString(strings.ToLower(s), "-"), "-.")
}

func automatic(agent Agent) string {
	command := agent.Program
	if command == "antigravity" {
		command = "agy"
	}
	model := namePart(agent.Model)
	first, rest, _ := strings.Cut(model, "-")
	switch first {
	case command, agent.Program, "claude", "gpt", "gemini", "grok":
		model = rest
		if version, tail, ok := strings.Cut(model, "-"); ok && strings.Trim(version, "0123456789.") == "" {
			model = tail
		}
	}
	parts := []string{command}
	for _, part := range []string{strings.TrimLeft(model, "."), namePart(agent.Effort)} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	name := strings.Join(parts, "-")
	if len(name) > panelWidth && len(parts) > 1 {
		name = strings.Join(parts[1:], "-")
	}
	return name
}

func (s *store) teamFor(me *member, agent Agent) (string, error) {
	if s.host != "" {
		return s.remoteTeam, nil
	}
	if me.matches(agent) {
		return me.Team, nil
	}
	if !filepath.IsAbs(agent.Dir) {
		return "", fmt.Errorf("Rex could not identify the launch folder")
	}
	dir, err := filepath.EvalSymlinks(agent.Dir)
	if err != nil {
		return "", err
	}
	if team := s.enrolled(dir); team != "" {
		if err := s.blocked[team]; err != nil {
			return "", err
		}
		err := checkTeam(filepath.Join(team, folder))
		if !os.IsNotExist(err) {
			return team, err
		}
	}
	// Rex can restore a member in a worktree. Only its own previous team
	// qualifies here. A new pane never inherits an enclosing team.
	if me == nil || me.Program != agent.Program {
		return "", nil
	}
	// Grok can reopen its own linked worktree outside the team folder.
	// Require the same worktree we saw this member use before the restart.
	if agent.Program == "grok" && me.Worktree != "" {
		if root := s.grokWorktree(dir, me.Team, agent.GrokHome); root != "" && sameFolder(root, me.Worktree) {
			return me.Team, nil
		}
	}
	for dir != filepath.Dir(dir) {
		if s.enrolled(dir) != "" {
			return "", nil
		}
		info, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil && (!info.Mode().IsRegular() || !linkedWorktree(dir, me.Team)) {
			return "", nil
		}
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		dir = filepath.Dir(dir)
		if sameFolder(dir, me.Team) {
			return me.Team, nil
		}
	}
	return "", nil
}

// Both submodules and linked worktrees have a .git file. Only the latter
// point directly into the team's .git/worktrees directory.
func linkedWorktree(dir, team string) bool {
	path := filepath.Join(dir, ".git")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if err != nil || !ok || target == "" {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	target, err = filepath.EvalSymlinks(target)
	if err != nil || !sameFolder(filepath.Dir(target), filepath.Join(team, ".git", "worktrees")) {
		return false
	}
	back, err := os.ReadFile(filepath.Join(target, "gitdir"))
	if err != nil {
		return false
	}
	entry := strings.TrimSpace(string(back))
	if !filepath.IsAbs(entry) {
		entry = filepath.Join(target, entry)
	}
	return sameFolder(entry, path)
}

// Outside the team, accept only the member's checkout under Grok's worktree
// root. A copy of a checkout with the same .git file is not that checkout.
func (s *store) grokWorktree(dir, team, root string) string {
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		root = filepath.Join(home, ".grok")
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(dir) {
		return ""
	}
	base, err := filepath.EvalSymlinks(filepath.Join(root, "worktrees"))
	if err != nil {
		return ""
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	// Grok can preserve the relative subdirectory used with --cwd. Never
	// cross another team or repository on the way to the checkout root.
	for strings.HasPrefix(dir, base+string(filepath.Separator)) {
		if s.enrolled(dir) != "" {
			return ""
		}
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil && linkedWorktree(dir, team) {
			return dir
		}
		if !os.IsNotExist(err) {
			return ""
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

func sameFolder(a, b string) bool {
	left, err := os.Stat(a)
	if err != nil {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && os.SameFile(left, right)
}

func (s *store) syncMember(pane string, agent Agent, explicit string) (*member, error) {
	if s.pointers[pane].Left && explicit == "" {
		return nil, nil
	}
	me := s.members[pane]
	launch := agent.Dir
	if me.matches(agent) {
		launch = me.Launch
	}
	team, err := s.teamFor(me, agent)
	if p := s.pointers[pane]; team == "" && p.active() && s.blocked[p.Team] != nil {
		return nil, s.blocked[p.Team]
	}
	if err != nil {
		return nil, err
	}
	if me != nil && me.Team != team {
		var keep pointer
		if team == "" {
			// An in-pane command can see the restart before the wake script.
			keep = pointer{Team: me.Team, Outside: agent.Dir}
		}
		if err := s.remove(me, keep); err != nil {
			return nil, err
		}
		me = nil
	}
	worktree := ""
	if s.host == "" && team != "" && agent.Program == "grok" {
		worktree = s.grokWorktree(agent.Cwd, team, agent.GrokHome)
	}
	if team == "" || (s.host == "" && me.matches(agent) && explicit == "" && me.Worktree == worktree) {
		return me, nil
	}
	if me == nil {
		me = &member{Address: Address{pane, team}, Host: s.host}
		root := filepath.Join(team, folder)
		for _, dir := range []string{filepath.Join(root, "team"), filepath.Join(root, "mail"), me.inbox()} {
			if err := ensureDir(dir); err != nil {
				return nil, err
			}
		}
	}
	if explicit != "" {
		me.Name, me.AutoName = explicit, false
	} else if me.Name == "" || (me.Program != agent.Program && me.AutoName) {
		base := automatic(agent)
		taken := map[string]bool{}
		for _, m := range s.members {
			if m.Team == team && m.Pane != pane {
				taken[m.Name] = true
			}
		}
		me.Name, me.AutoName = base, true
		for n := 2; taken[me.Name]; n++ {
			me.Name = fmt.Sprintf("%s-%d", base, n)
		}
	}
	if !validName.MatchString(me.Name) {
		return nil, fmt.Errorf("invalid agent name %q", me.Name)
	}
	if !me.matches(agent) {
		me.resetCues()
	}
	me.PID, me.Program, me.Launch = agent.PID, agent.Program, launch
	me.Started, me.Worktree = agent.Started, worktree
	if err := me.save(); err != nil {
		return nil, err
	}
	p := pointer{Team: team, Host: s.host}
	if s.host != "" {
		p.Changed = s.now
	}
	if err := save(s.pointerPath(pane), p); err != nil {
		return nil, err
	}
	s.members[pane] = me
	return me, nil
}

func (s *store) joined(me *member, out io.Writer) error {
	var names []string
	for _, m := range s.active() {
		if m.Team == me.Team {
			names = append(names, m.Name+" ("+m.Pane+")")
		}
	}
	if _, err := fmt.Fprintf(out, "Joined as %s. Team %q (%q): %s\n", me.Name, filepath.Base(me.Team), me.Team, strings.Join(names, ", ")); err != nil {
		return err
	}
	return s.summary(me.Address, out)
}

func (s *store) exact(dst Address) (*member, error) {
	if p := s.pointers[dst.Pane]; p.active() && s.blocked[p.Team] != nil {
		return nil, s.blocked[p.Team]
	}
	m := s.members[dst.Pane]
	if m == nil {
		return nil, fmt.Errorf("pane not joined or gone: %s", dst.Pane)
	}
	if dst.Team != "" && dst.Team != m.Team {
		return nil, fmt.Errorf("pane changed teams: %s", dst.Pane)
	}
	return m, nil
}

func (s *store) resolve(me *member, target string) (*member, error) {
	if paneID.MatchString(target) {
		return s.exact(Address{Pane: target})
	}
	var matches, local []*member
	var choices []string
	located := true
	for _, m := range s.active() {
		if me.Team != m.Team || me.Pane == m.Pane || m.Name != target {
			continue
		}
		matches = append(matches, m)
		choices = append(choices, m.Pane)
		if m.Host != me.Host {
			continue
		}
		if s.windows[m.Pane] == "" {
			located = false
		}
		if tab := s.windows[me.Pane]; tab != "" && tab == s.windows[m.Pane] {
			local = append(local, m)
		}
	}
	switch {
	case len(matches) == 1:
		return matches[0], nil
	case located && len(local) == 1:
		return local[0], nil
	case len(matches) == 0:
		if me.Name == target {
			return nil, fmt.Errorf("no other joined agent named %q in %q", target, me.Team)
		}
		return nil, fmt.Errorf("no joined agent %q in %q", target, me.Team)
	default:
		return nil, fmt.Errorf("ambiguous name %q, choose pane ID from %s", target, strings.Join(choices, ", "))
	}
}
