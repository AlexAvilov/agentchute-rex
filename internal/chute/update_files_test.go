package chute

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const newRules = begin + "\nNew team rules\n" + end + "\n"

func updateTarget(t *testing.T) string {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	target, err := filepath.EvalSymlinks(program)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// listing is every entry below dir with its size and mode, to show that a
// read-only step left the folder as it was.
func listing(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	must(t, filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		b.WriteString(path + " " + info.Mode().String() + " ")
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b.Write(data)
		}
		b.WriteString("\n")
		return nil
	}))
	return b.String()
}

// team enrolls one more folder with the fixture's program.
func (f *fixture) enroll() string {
	f.t.Helper()
	dir := tempDir(f.t)
	must(f.t, f.app("", io.Discard).setup(dir))
	return dir
}

func skippedBy(list []skippedTeam) map[string]skippedTeam {
	m := map[string]skippedTeam{}
	for _, s := range list {
		m[s.Path] = s
	}
	return m
}

func paths(teams []approvedTeam) []string {
	var out []string
	for _, t := range teams {
		out = append(out, t.Path)
	}
	return out
}

func TestUpdateConfigReference(t *testing.T) {
	f := newFixture(t)
	app := f.app("", io.Discard)
	config := filepath.Join(f.home, "rex.lua")
	bin := tempDir(t)
	target := filepath.Join(bin, "agentchute-rex")
	write(t, target, "program", 0755)
	// The real reopen rules call rex.exec too, and that is no second start.
	set := func(program string) {
		write(t, config, string(renderConfig(program, `local found = rex.exec({ "/bin/sh", "-c", "true" })`)), 0600)
	}
	accept := func(program string) {
		t.Helper()
		set(program)
		ref, err := app.configForUpdate(target)
		if err != nil || ref != (configRef{true, program}) {
			t.Fatalf("%q: got %+v, %v", program, ref, err)
		}
	}
	refuse := func(want string) {
		t.Helper()
		ref, err := app.configForUpdate(target)
		if err == nil || ref != (configRef{}) || !strings.Contains(err.Error(), want) || !strings.HasSuffix(err.Error(), ": run agentchute-rex init in a team folder with the copy Rex should use") || !strings.Contains(err.Error(), config) || !strings.Contains(err.Error(), strconv.Quote(target)) {
			t.Fatalf("expected %q, got %+v, %v", want, ref, err)
		}
	}

	// No file is no reference and no complaint.
	must(t, os.Remove(config))
	if ref, err := app.configForUpdate(target); err != nil || ref != (configRef{}) {
		t.Fatalf("missing rex.lua: %+v, %v", ref, err)
	}

	accept(target)

	// A link to the target, or through a linked folder, is the target, and
	// the spelling in rex.lua is kept.
	link := filepath.Join(tempDir(t), "tool")
	must(t, os.Symlink(target, link))
	accept(link)
	folderLink := filepath.Join(tempDir(t), "bin")
	must(t, os.Symlink(bin, folderLink))
	accept(filepath.Join(folderLink, "agentchute-rex"))

	// Another program.
	other := filepath.Join(bin, "other")
	write(t, other, "program", 0755)
	set(other)
	refuse(other)
	refuse(target)
	set(filepath.Join(bin, "missing"))
	refuse("missing")

	// A second name for the same file keeps the old program after the
	// target is replaced, so it is refused, in the same folder or elsewhere.
	second := filepath.Join(bin, "second")
	must(t, os.Link(target, second))
	set(second)
	refuse(second)
	elsewhere := filepath.Join(tempDir(t), "agentchute-rex")
	must(t, os.Link(target, elsewhere))
	set(elsewhere)
	refuse(elsewhere)
	// The extra names do not spoil the target itself.
	accept(target)

	// Other capitals name the target only on a disk that ignores case.
	capitals := filepath.Join(bin, "AgentChute-Rex")
	if _, err := os.Lstat(capitals); err == nil {
		accept(capitals)
	} else {
		write(t, capitals, "another program", 0755)
		set(capitals)
		refuse(capitals)
	}

	// Names that need escapes survive the way through rex.lua.
	odd := filepath.Join(tempDir(t), "with space \"quote\" \\ é\n")
	must(t, os.Mkdir(odd, 0755))
	oddTarget := filepath.Join(odd, "agentchute-rex")
	write(t, oddTarget, "program", 0755)
	set(oddTarget)
	if ref, err := app.configForUpdate(oddTarget); err != nil || ref.Program != oddTarget {
		t.Fatalf("odd name: %+v, %v", ref, err)
	}

	// Anything but the one line that init writes.
	for text, want := range map[string]string{
		"-- nothing here\n":                                          "first line does not start the wake program",
		"\n" + wakeLine(target) + "\n":                               "first line does not start the wake program",
		" " + wakeLine(target) + "\n":                                "first line does not start the wake program",
		"--[[\n" + wakeLine(target) + "\n]]\n":                       "first line does not start the wake program",
		wakeLine(target) + "\n" + wakeLine(target) + "\n":            "more than once",
		wakeLine(target) + "\n  " + wakeLine("/x/y") + "\n":          "more than once",
		wakeLine(target) + "\n" + `rex.exec({"/x/y","wake"})` + "\n": "more than once",
		// A second start behind more than the limit is not a prefix that passes.
		wakeLine(target) + "\n--" + strings.Repeat("x", maxConfig) + "\n" + wakeLine("/x/y") + "\n": "too large",
		`rex.exec({ "` + target + `", "--x", "wake" })` + "\n":                                      "changed by hand",
		`rex.exec({ ` + target + `, "wake" })` + "\n":                                               "changed by hand",
		`rex.exec({ "agentchute-rex", "wake" })` + "\n":                                             "changed by hand",
		`rex.exec({ "/a\9", "wake" })` + "\n":                                                       "changed by hand",
		`rex.exec({ "/a\999", "wake" })` + "\n":                                                     "changed by hand",
		`rex.exec({ , "wake" })` + "\n":                                                             "changed by hand",
	} {
		write(t, config, text, 0600)
		refuse(want)
	}

	// rex.lua itself must be a plain file.
	must(t, os.Remove(config))
	real := filepath.Join(tempDir(t), "rex.lua")
	write(t, real, string(renderConfig(target, "rules")), 0600)
	must(t, os.Symlink(real, config))
	refuse("not a plain file")
}

func TestUpdateInventoryReadsAndChangesNothing(t *testing.T) {
	f := newFixture(t)
	target := updateTarget(t)
	app := f.app("", io.Discard)
	app.Instructions = newRules

	current := f.enroll()
	write(t, filepath.Join(current, "AGENTS.md"), newRules, 0644)
	old := f.team // holds the block of the release before

	noState := f.enroll()
	write(t, filepath.Join(noState, "AGENTS.md"), newRules, 0644)
	must(t, os.RemoveAll(filepath.Join(noState, folder)))
	noStateOld := f.enroll()
	must(t, os.RemoveAll(filepath.Join(noStateOld, folder)))
	linked := f.enroll()
	must(t, os.Rename(linked, linked+"-moved"))
	must(t, os.Symlink(linked+"-moved", linked))
	gone := f.enroll()
	must(t, os.RemoveAll(gone))
	noBlock := f.enroll()
	write(t, filepath.Join(noBlock, "AGENTS.md"), "my own rules\n", 0644)
	broken := f.enroll()
	write(t, filepath.Join(broken, "AGENTS.md"), begin+"\nno end\n", 0644)
	noFile := f.enroll()
	must(t, os.Remove(filepath.Join(noFile, "AGENTS.md")))
	linkFile := f.enroll()
	must(t, os.Rename(filepath.Join(linkFile, "AGENTS.md"), filepath.Join(linkFile, "RULES.md")))
	must(t, os.Symlink("RULES.md", filepath.Join(linkFile, "AGENTS.md")))
	loose := f.enroll()
	must(t, os.Chmod(filepath.Join(loose, folder), 0777))
	stateFile := f.enroll()
	must(t, os.RemoveAll(filepath.Join(stateFile, folder)))
	write(t, filepath.Join(stateFile, folder), "", 0600)

	all := []string{current, old, noState, noStateOld, linked, linked + "-moved", noBlock, broken, noFile, linkFile, loose, stateFile, f.home}
	before := ""
	for _, dir := range all {
		before += listing(t, dir)
	}

	inv, err := app.inventoryForUpdate(target)
	must(t, err)
	want := []string{current, old}
	slices.Sort(want)
	if got := paths(inv.Approved.Teams); !slices.Equal(got, want) {
		t.Fatalf("approved %v, want %v", got, want)
	}
	for _, team := range inv.Approved.Teams {
		info, err := os.Stat(team.Path)
		must(t, err)
		id, ok := sysStat(info)
		if !ok || id.dev != team.Dev || id.ino != team.Ino || team.Ino == 0 {
			t.Fatalf("identity of %q: %+v", team.Path, team)
		}
	}
	if !inv.BlocksDirty || inv.RulesDirty || !inv.Approved.Config.Exists {
		t.Fatalf("inventory %+v", inv)
	}
	skipped := skippedBy(inv.Skipped)
	for path, want := range map[string]skippedTeam{
		noState:    {Reason: folder + " removed"},
		noStateOld: {Reason: folder + " removed", OldBlock: true},
		linked:     {Reason: "folder was moved or replaced by a link"},
		gone:       {Reason: "folder is gone"},
		noBlock:    {Reason: "no AgentChute block in AGENTS.md"},
		broken:     {Reason: "broken AgentChute block in AGENTS.md", OldBlock: true},
		noFile:     {Reason: "no AGENTS.md"},
		linkFile:   {Reason: "AGENTS.md is not a plain file"},
		loose:      {Reason: folder + " is writable by others", OldBlock: true},
		stateFile:  {Reason: folder + " is not a folder", OldBlock: true},
	} {
		want.Path = path
		if skipped[path] != want {
			t.Errorf("%q: got %+v, want %+v", path, skipped[path], want)
		}
	}
	if len(inv.Skipped) != 10 {
		t.Fatalf("skipped %+v", inv.Skipped)
	}
	after := ""
	for _, dir := range all {
		after += listing(t, dir)
	}
	if before != after {
		t.Fatalf("inventory changed files:\n%s\nbecame\n%s", before, after)
	}
	if _, err := os.Lstat(gone); !os.IsNotExist(err) {
		t.Fatalf("a removed team folder came back: %v", err)
	}

	// Rules that differ are seen, also when no block does.
	app.Rules = "other rules"
	if inv, err = app.inventoryForUpdate(target); err != nil || !inv.RulesDirty {
		t.Fatalf("rules: %+v, %v", inv, err)
	}

	// A damaged team list stops everything and is not repaired.
	list := filepath.Join(f.home, "teams.json")
	write(t, list, "{", 0600)
	if _, err := app.inventoryForUpdate(target); err == nil || !strings.Contains(err.Error(), "invalid team list") {
		t.Fatalf("damaged list: %v", err)
	}
	if read(t, list) != "{" {
		t.Fatal("the damaged list was rewritten")
	}
	// No list is no team.
	must(t, os.Remove(list))
	if inv, err := app.inventoryForUpdate(target); err != nil || len(inv.Approved.Teams)+len(inv.Skipped) != 0 || !inv.Approved.Config.Exists {
		t.Fatalf("no list: %+v, %v", inv, err)
	}
	// No home folder is nothing at all, and none is made.
	app.Home = filepath.Join(tempDir(t), "none")
	inv, err = app.inventoryForUpdate(target)
	if err != nil || inv.Approved.Config.Exists || len(inv.Approved.Teams)+len(inv.Skipped) != 0 || inv.BlocksDirty || inv.RulesDirty {
		t.Fatalf("no home: %+v, %v", inv, err)
	}
	res, err := app.refreshFiles(target, inv.Approved, false)
	if err != nil || len(res.Failures) != 0 || res.ConfigOK || res.Updated != 0 {
		t.Fatalf("no home refresh: %+v, %v", res, err)
	}
	must(t, acknowledgeReload(app.Home, time.Now()))
	if _, err := os.Lstat(app.Home); !os.IsNotExist(err) {
		t.Fatalf("home folder was made: %v", err)
	}
}

func TestUpdateRefreshWritesOnlyWhatWasApproved(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("needs an ordinary user: root writes to a read-only folder")
	}
	f := newFixture(t)
	target := updateTarget(t)
	var warnings bytes.Buffer
	app := f.app("", io.Discard)
	app.Err = &warnings
	app.Instructions = newRules
	app.Rules = "new reopen rules"
	config := filepath.Join(f.home, "rex.lua")
	marker := filepath.Join(f.home, reloadMarker)
	must(t, os.Remove(marker))
	oldText := "# Mine\r\n\r\n" + begin + "\r\nTeam rules\r\n" + end + "\r\n\r\nafter\r\n"
	agents := func(dir string) string { return filepath.Join(dir, "AGENTS.md") }

	plain := f.team
	write(t, agents(plain), oldText, 0640)
	edited := f.enroll()
	swapped := f.enroll()
	delisted := f.enroll()
	readOnly := f.enroll()
	current := f.enroll()
	write(t, agents(current), newRules, 0644)
	revived := f.enroll()
	must(t, os.Rename(filepath.Join(revived, folder), filepath.Join(revived, "state")))
	// Old instructions above one team and a CLAUDE.md that hides another.
	write(t, filepath.Join(plain, "CLAUDE.md"), "my notes\n", 0644)

	inv, err := app.inventoryForUpdate(target)
	must(t, err)
	want := []string{plain, edited, swapped, delisted, readOnly, current}
	slices.Sort(want)
	if got := paths(inv.Approved.Teams); !slices.Equal(got, want) || len(inv.Skipped) != 1 || !inv.BlocksDirty || !inv.RulesDirty {
		t.Fatalf("inventory %+v", inv)
	}

	// Everything below happens after the person has said yes.
	late := f.enroll()                                                                  // init in another folder
	must(t, os.Rename(filepath.Join(revived, "state"), filepath.Join(revived, folder))) // a skipped folder made whole
	write(t, agents(edited), "my new words\n"+read(t, agents(edited))+"more words\n", 0644)
	must(t, os.Rename(swapped, swapped+"-real"))
	must(t, os.Mkdir(swapped, 0755))
	must(t, os.Mkdir(filepath.Join(swapped, folder), 0700))
	write(t, agents(swapped), rules, 0644)
	var list []string
	must(t, load(filepath.Join(f.home, "teams.json"), &list))
	list = slices.DeleteFunc(list, func(s string) bool { return s == delisted })
	must(t, save(filepath.Join(f.home, "teams.json"), list))
	must(t, os.Chmod(readOnly, 0555))
	t.Cleanup(func() { os.Chmod(readOnly, 0755) })

	whole, err := os.Stat(agents(plain))
	must(t, err)
	res, err := app.refreshFiles(target, inv.Approved, false)
	must(t, err)
	if res.Updated != 3 || res.Changed != 2 || !res.ConfigOK {
		t.Fatalf("result %+v", res)
	}
	// The new text arrives as a new file under the old name, so a kill
	// leaves one whole file or the other.
	if now, err := os.Stat(agents(plain)); err != nil || os.SameFile(whole, now) {
		t.Fatalf("AGENTS.md was written in place: %v", err)
	}
	if got := read(t, agents(plain)); got != strings.ReplaceAll(oldText, "Team rules", "New team rules") {
		t.Fatalf("plain team: %q", got)
	}
	if info, err := os.Stat(agents(plain)); err != nil || info.Mode().Perm() != 0640 {
		t.Fatalf("mode of the rewritten file: %v, %v", info.Mode(), err)
	}
	if got := read(t, agents(edited)); got != "my new words\n"+newRules+"more words\n" {
		t.Fatalf("edited team lost words: %q", got)
	}
	for _, dir := range []string{late, revived, swapped, swapped + "-real", delisted, readOnly} {
		if got := read(t, agents(dir)); got != rules {
			t.Errorf("%q was touched: %q", dir, got)
		}
	}
	skipped := skippedBy(res.Skipped)
	if len(res.Skipped) != 2 || skipped[swapped].Reason != "another folder took its place" || !skipped[swapped].OldBlock || skipped[delisted].Reason != "no longer in the team list" {
		t.Fatalf("skipped %+v", res.Skipped)
	}
	if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Error(), strconv.Quote(readOnly)+": cannot write AGENTS.md: permission denied") {
		t.Fatalf("failures %v", res.Failures)
	}
	for _, dir := range want {
		entries, err := os.ReadDir(dir)
		must(t, err)
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".tmp-") {
				t.Errorf("left %q in %q", entry.Name(), dir)
			}
		}
	}
	if got := read(t, config); got != string(renderConfig(updateProgram(t), "new reopen rules")) {
		t.Fatalf("rex.lua: %q", got)
	}
	if pending, err := reloadPending(f.home); err != nil || !pending {
		t.Fatalf("no reload reminder after new rules: %v", err)
	}
	if n := strings.Count(warnings.String(), "may skip this folder's AGENTS.md"); n != 1 {
		t.Fatalf("warnings: %q", warnings.String())
	}

	// A second run, with a new approval, takes the folders that came up
	// in between, finds the read-only folder again and does not hang. It
	// neither sets nor clears the reminder when rex.lua is in step.
	inv, err = app.inventoryForUpdate(target)
	must(t, err)
	if !inv.BlocksDirty || inv.RulesDirty || len(inv.Approved.Teams) != 7 || len(inv.Skipped) != 0 {
		t.Fatalf("second inventory %+v", inv)
	}
	res, err = app.refreshFiles(target, inv.Approved, false)
	must(t, err)
	if res.Updated != 6 || res.Changed != 3 || len(res.Failures) != 1 || !res.ConfigOK {
		t.Fatalf("second result %+v", res)
	}
	for _, dir := range []string{late, revived, swapped} {
		if got := read(t, agents(dir)); got != newRules {
			t.Errorf("%q was not refreshed by the second run: %q", dir, got)
		}
	}
	if res, err = app.refreshFiles(target, inv.Approved, false); err != nil || res.Updated != 6 || res.Changed != 0 || len(res.Failures) != 1 {
		t.Fatalf("repeat result %+v, %v", res, err)
	}
	if pending, _ := reloadPending(f.home); !pending {
		t.Fatal("an equal rex.lua cleared the reminder")
	}
	must(t, os.Remove(marker))
	before, err := os.Stat(config)
	must(t, err)
	if res, err = app.refreshFiles(target, inv.Approved, false); err != nil || !res.ConfigOK {
		t.Fatalf("third result %+v, %v", res, err)
	}
	if pending, _ := reloadPending(f.home); pending {
		t.Fatal("an equal rex.lua set the reminder")
	}
	// A running wake script for a host that differs leaves the reminder,
	// and rex.lua is not written again for it.
	if res, err = app.refreshFiles(target, inv.Approved, true); err != nil || !res.ConfigOK {
		t.Fatalf("host result %+v, %v", res, err)
	}
	if pending, _ := reloadPending(f.home); !pending {
		t.Fatal("no reminder for a host wake script that differs")
	}
	if after, err := os.Stat(config); err != nil || !os.SameFile(before, after) {
		t.Fatalf("rex.lua was written again: %v", err)
	}
}

// updateProgram is the program path as the fixture's init wrote it.
func updateProgram(t *testing.T) string {
	t.Helper()
	program, err := os.Executable()
	must(t, err)
	return program
}

func TestUpdateLeavesChangedConfigAlone(t *testing.T) {
	f := newFixture(t)
	target := updateTarget(t)
	app := f.app("", io.Discard)
	app.Instructions = newRules
	app.Rules = "new reopen rules"
	config := filepath.Join(f.home, "rex.lua")
	marker := filepath.Join(f.home, reloadMarker)
	agents := filepath.Join(f.team, "AGENTS.md")
	fresh := func() inventory {
		t.Helper()
		write(t, agents, rules, 0644)
		os.Remove(marker)
		inv, err := app.inventoryForUpdate(target)
		must(t, err)
		return inv
	}
	check := func(res fileResult, err error, want, text string) {
		t.Helper()
		must(t, err)
		if res.ConfigOK || len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Error(), want) {
			t.Fatalf("result %+v", res)
		}
		if got := read(t, config); got != text {
			t.Fatalf("rex.lua was rewritten: %q", got)
		}
		if pending, _ := reloadPending(f.home); pending {
			t.Fatal("reminder without a write")
		}
		// The team folders are still done.
		if res.Updated != 1 || res.Changed != 1 || read(t, agents) != newRules {
			t.Fatalf("team not refreshed: %+v", res)
		}
	}

	// rex.lua made by an init after the question.
	must(t, os.Remove(config))
	inv := fresh()
	if inv.Approved.Config.Exists || inv.RulesDirty {
		t.Fatalf("inventory %+v", inv)
	}
	must(t, f.app("", io.Discard).setup(f.team))
	text := read(t, config)
	write(t, agents, rules, 0644)
	os.Remove(marker)
	res, err := app.refreshFiles(target, inv.Approved, true)
	check(res, err, "changed after the plan was shown", text)

	// Pointed at another program after the question.
	inv = fresh()
	other := filepath.Join(tempDir(t), "agentchute-rex")
	write(t, other, "program", 0755)
	text = string(renderConfig(other, "their rules"))
	write(t, config, text, 0600)
	res, err = app.refreshFiles(target, inv.Approved, false)
	check(res, err, other, text)

	// Spelled another way after the question, though it is still the target.
	write(t, config, string(renderConfig(updateProgram(t), "")), 0600)
	inv = fresh()
	link := filepath.Join(tempDir(t), "link")
	must(t, os.Symlink(target, link))
	text = string(renderConfig(link, ""))
	write(t, config, text, 0600)
	res, err = app.refreshFiles(target, inv.Approved, false)
	check(res, err, "changed after the plan was shown", text)

	// Removed after the question: nothing is made.
	write(t, config, string(renderConfig(updateProgram(t), "")), 0600)
	inv = fresh()
	must(t, os.Remove(config))
	res, err = app.refreshFiles(target, inv.Approved, false)
	must(t, err)
	if _, statErr := os.Lstat(config); !os.IsNotExist(statErr) || res.ConfigOK || len(res.Failures) != 1 {
		t.Fatalf("removed config: %+v, %v", res, statErr)
	}

	// A damaged team list stops the refresh before any write.
	must(t, f.app("", io.Discard).setup(f.team))
	inv = fresh()
	write(t, filepath.Join(f.home, "teams.json"), "[1]", 0600)
	if _, err := app.refreshFiles(target, inv.Approved, false); err == nil || !strings.Contains(err.Error(), "invalid team list") {
		t.Fatalf("damaged list: %v", err)
	}
	if read(t, agents) != rules {
		t.Fatal("a team was written with a damaged list")
	}
}

func TestReloadReminder(t *testing.T) {
	f := newFixture(t)
	marker := filepath.Join(f.home, reloadMarker)
	pending := func() bool {
		t.Helper()
		p, err := reloadPending(f.home)
		must(t, err)
		return p
	}
	// The first init wrote rex.lua, and Rex has not loaded it.
	if !pending() {
		t.Fatal("init wrote rex.lua without a reminder")
	}
	written := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	must(t, os.Chtimes(marker, written, written))
	// Rex started the wake program before, at, or just after the write:
	// the reminder stays.
	for _, began := range []time.Time{written.Add(-time.Hour), written, written.Add(900 * time.Millisecond)} {
		must(t, acknowledgeReload(f.home, began))
		if !pending() {
			t.Fatalf("a start at %v cleared a reminder written at %v", began, written)
		}
	}
	// A start more than a second later has read the new file.
	must(t, acknowledgeReload(f.home, written.Add(1100*time.Millisecond)))
	if pending() {
		t.Fatal("the reminder outlived a later start from Rex's config")
	}
	must(t, acknowledgeReload(f.home, written.Add(time.Hour)))

	// init with nothing new asks for no reload, init with new rules does.
	app := f.app("", io.Discard)
	must(t, app.setup(f.team))
	if pending() {
		t.Fatal("an unchanged rex.lua set the reminder")
	}
	app.Rules = "new reopen rules"
	must(t, app.setup(f.team))
	if !pending() {
		t.Fatal("init changed rex.lua without a reminder")
	}
	// Something that is not a plain file is no reminder and is left alone.
	must(t, os.Remove(marker))
	must(t, os.Mkdir(marker, 0700))
	if pending() {
		t.Fatal("a folder counted as the reminder")
	}
	must(t, acknowledgeReload(f.home, time.Now().Add(time.Hour)))
	if _, err := os.Lstat(marker); err != nil {
		t.Fatal("a folder in the reminder's place was removed")
	}
}

func TestRenderBlock(t *testing.T) {
	for _, tc := range []struct {
		name, prior string
		insert      bool
		want        string
		changed     bool
		err         error
	}{
		{"insert into empty", "", true, newRules, true, nil},
		{"insert after text", "mine", true, "mine\n" + newRules, true, nil},
		{"no insert", "mine\n", false, "", false, errNoBlock},
		{"replace", "a\n" + rules + "b\n", false, "a\n" + newRules + "b\n", true, nil},
		{"same", "a\n" + newRules + "b\n", false, "a\n" + newRules + "b\n", false, nil},
		{"line endings kept", "a\r\n" + strings.ReplaceAll(rules, "\n", "\r\n"), false, "a\r\n" + strings.ReplaceAll(newRules, "\n", "\r\n"), true, nil},
		{"two blocks", rules + rules, true, "", false, errBrokenBlock},
		{"end before begin", end + "\n" + begin + "\n", false, "", false, errBrokenBlock},
		{"begin only", begin + "\n", true, "", false, errBrokenBlock},
	} {
		got, changed, err := renderBlock(tc.prior, newRules, tc.insert)
		if got != tc.want || changed != tc.changed || err != tc.err {
			t.Errorf("%s: got %q, %v, %v", tc.name, got, changed, err)
		}
	}
	if _, _, err := renderBlock("", "no markers", true); err == nil {
		t.Error("instructions without markers were accepted")
	}
}

// update refuses a rex.lua that seems to start the wake program twice. The
// reopen rules that ship in rex.lua must never look like that, or update
// would refuse every machine.
func TestUpdateAcceptsTheShippedRules(t *testing.T) {
	var shipped []string
	for _, name := range []string{"codex-rule.lua", "grok-rule.lua", "antigravity-rule.lua"} {
		shipped = append(shipped, read(t, filepath.Join("..", "..", "wake", name)))
	}
	program := "/usr/local/bin/agentchute-rex"
	got, err := configProgram(renderConfig(program, strings.Join(shipped, "\n")))
	if err != nil || got != program {
		t.Fatalf("the shipped rules do not pass: %q, %v", got, err)
	}
	main := read(t, filepath.Join("..", "..", "main.go"))
	for _, name := range []string{"codex-rule.lua", "grok-rule.lua", "antigravity-rule.lua"} {
		if !strings.Contains(main, "wake/"+name) {
			t.Errorf("main.go no longer embeds wake/%s: check this test's list of rule files", name)
		}
	}
	if n := strings.Count(main, "-rule.lua"); n != 3 {
		t.Errorf("main.go names %d rule files, this test knows 3", n)
	}
}

// The home folder is bound like a team folder: what the plan was made for is
// what is written, also when a link above it is pointed elsewhere.
func TestUpdateHomeIsBoundToThePlan(t *testing.T) {
	f := newFixture(t)
	target := updateTarget(t)
	base := tempDir(t)
	real, other := filepath.Join(base, "real"), filepath.Join(base, "other")
	for _, dir := range []string{real, other} {
		must(t, os.MkdirAll(filepath.Join(dir, "h"), 0700))
	}
	link := filepath.Join(base, "link")
	must(t, os.Symlink(real, link))
	app := f.app("", io.Discard)
	app.Home = filepath.Join(link, "h")
	must(t, app.setup(f.team))
	must(t, os.Remove(filepath.Join(real, "h", reloadMarker)))
	realConfig := read(t, filepath.Join(real, "h", "rex.lua"))
	// The other folder looks like a home of the same program.
	otherConfig := string(renderConfig(updateProgram(t), "their rules"))
	write(t, filepath.Join(other, "h", "rex.lua"), otherConfig, 0600)
	write(t, filepath.Join(other, "h", "teams.json"), "[]\n", 0600)
	otherBefore := listing(t, other)

	app.Instructions, app.Rules = newRules, "new reopen rules"
	inv, err := app.inventoryForUpdate(target)
	must(t, err)
	if !inv.Approved.Home.Exists || inv.Approved.Home.Ino == 0 || len(inv.Approved.Teams) != 1 || !inv.RulesDirty {
		t.Fatalf("inventory %+v", inv)
	}

	// The link is pointed at the other folder after the person said yes.
	must(t, os.Remove(link))
	must(t, os.Symlink(other, link))
	res, err := app.refreshFiles(target, inv.Approved, true)
	must(t, err)
	if res.ConfigOK || res.Updated != 0 || len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Error(), "is not the folder the plan was made for") {
		t.Fatalf("result %+v", res)
	}
	if got := listing(t, other); got != otherBefore {
		t.Fatalf("the other folder was written:\n%s", got)
	}
	if read(t, filepath.Join(real, "h", "rex.lua")) != realConfig || read(t, filepath.Join(f.team, "AGENTS.md")) != rules {
		t.Fatal("something was refreshed through a home that is not the planned one")
	}

	// Pointed elsewhere while the refresh already has the folder open:
	// everything still lands in the folder that was opened.
	must(t, os.Remove(link))
	must(t, os.Symlink(real, link))
	home, err := openHome(app.Home)
	must(t, err)
	defer home.close()
	must(t, os.Remove(link))
	must(t, os.Symlink(other, link))
	must(t, home.locked(time.Second, func() error {
		if err := home.markReload(); err != nil {
			return err
		}
		return replaceIn(home.root, "rex.lua", []byte("written through the handle\n"), 0600)
	}))
	if got := listing(t, other); got != otherBefore {
		t.Fatalf("the other folder was written through an open handle:\n%s", got)
	}
	if read(t, filepath.Join(real, "h", "rex.lua")) != "written through the handle\n" {
		t.Fatal("the write did not land in the opened folder")
	}
	if pending, _ := reloadPending(filepath.Join(real, "h")); !pending {
		t.Fatal("the reminder did not land in the opened folder")
	}
	if ref, _, err := home.config(target); err == nil || ref.Exists {
		t.Fatalf("a rex.lua without the wake line passed: %+v", ref)
	}

	// A home that is a link itself, or open to others, is refused.
	if _, err := app.refreshFiles(target, inv.Approved, false); err != nil {
		t.Fatalf("a home that is not the planned one must be a failure in the result, got %v", err)
	}
	app.Home = link
	if _, err := app.inventoryForUpdate(target); err == nil || !strings.Contains(err.Error(), "must be a directory") {
		t.Fatalf("home as a link: %v", err)
	}
	app.Home = filepath.Join(real, "h")
	must(t, os.Chmod(app.Home, 0777))
	if _, err := app.inventoryForUpdate(target); err == nil || !strings.Contains(err.Error(), "writable by others") {
		t.Fatalf("home open to others: %v", err)
	}
}

// The files in the home folder are never reached through a link at their name.
func TestUpdateFollowsNoLinkInTheHomeFolder(t *testing.T) {
	f := newFixture(t)
	target := updateTarget(t)
	app := f.app("", io.Discard)
	app.Instructions, app.Rules = newRules, "new reopen rules"
	marker := filepath.Join(f.home, reloadMarker)
	outside := tempDir(t)
	inv, err := app.inventoryForUpdate(target)
	must(t, err)

	// The reminder's name holds a link: the reminder replaces the link and
	// the file it led to stays as it was.
	must(t, os.Remove(marker))
	write(t, filepath.Join(outside, "kept"), "kept", 0600)
	must(t, os.Symlink(filepath.Join(outside, "kept"), marker))
	res, err := app.refreshFiles(target, inv.Approved, false)
	must(t, err)
	if !res.ConfigOK || len(res.Failures) != 0 || read(t, filepath.Join(outside, "kept")) != "kept" {
		t.Fatalf("result %+v", res)
	}
	if info, err := os.Lstat(marker); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the reminder is not a plain file: %v", err)
	}

	// The lock's name holds a link: nothing is locked or made through it,
	// and nothing is written.
	write(t, filepath.Join(f.team, "AGENTS.md"), rules, 0644)
	must(t, os.Remove(filepath.Join(f.home, "store.lock")))
	must(t, os.Symlink(filepath.Join(outside, "lock"), filepath.Join(f.home, "store.lock")))
	if _, err := app.refreshFiles(target, inv.Approved, false); err == nil {
		t.Fatal("a lock behind a link was used")
	}
	if _, err := os.Lstat(filepath.Join(outside, "lock")); !os.IsNotExist(err) {
		t.Fatalf("a file was made through the link: %v", err)
	}
	// Also when the link stays inside the home folder.
	must(t, os.Remove(filepath.Join(f.home, "store.lock")))
	must(t, os.Symlink("lock-elsewhere", filepath.Join(f.home, "store.lock")))
	if _, err := app.refreshFiles(target, inv.Approved, false); err == nil {
		t.Fatal("a lock behind a link inside the home folder was used")
	}
	if _, err := os.Lstat(filepath.Join(f.home, "lock-elsewhere")); !os.IsNotExist(err) {
		t.Fatalf("a file was made through the link inside the home folder: %v", err)
	}
	if read(t, filepath.Join(f.team, "AGENTS.md")) != rules {
		t.Fatal("a team was written without the lock")
	}
	if err := acknowledgeReload(f.home, time.Now().Add(time.Hour)); err == nil {
		t.Fatal("the reminder was cleared without the lock")
	}
	if pending, _ := reloadPending(f.home); !pending {
		t.Fatal("the reminder is gone although the lock could not be taken")
	}

	// The team list's name holds a link: not read.
	must(t, os.Remove(filepath.Join(f.home, "store.lock")))
	list := filepath.Join(f.home, "teams.json")
	must(t, os.Rename(list, filepath.Join(outside, "teams.json")))
	must(t, os.Symlink(filepath.Join(outside, "teams.json"), list))
	if _, err := app.inventoryForUpdate(target); err == nil || !strings.Contains(err.Error(), "is not a regular file") {
		t.Fatalf("team list behind a link: %v", err)
	}
}

// update ignores Ctrl-C while it writes, so it must not wait without end for
// a store lock that a stopped command holds.
func TestUpdateGivesUpOnABusyStore(t *testing.T) {
	f := newFixture(t)
	target := updateTarget(t)
	app := f.app("", io.Discard)
	app.Instructions, app.Rules = newRules, "new reopen rules"
	inv, err := app.inventoryForUpdate(target)
	must(t, err)
	before := listing(t, f.home) + listing(t, f.team)
	held, err := lockFile(f.home, "store.lock")
	must(t, err)
	defer held.Close()
	old := lockWait
	lockWait = 300 * time.Millisecond
	defer func() { lockWait = old }()

	start := time.Now()
	res, err := app.refreshFiles(target, inv.Approved, true)
	if !errors.Is(err, errStoreBusy) || res.Updated != 0 || res.ConfigOK {
		t.Fatalf("busy store: %+v, %v", res, err)
	}
	if waited := time.Since(start); waited < 250*time.Millisecond || waited > 5*time.Second {
		t.Fatalf("waited %v for the store lock", waited)
	}
	if !strings.Contains(err.Error(), strconv.Quote(filepath.Join(f.home, "store.lock"))) {
		t.Fatalf("the message does not name the lock file: %v", err)
	}
	// A start of Rex must not wait for us: clearing the reminder is one
	// try, and the reminder stays when the lock is busy.
	lockWait = time.Hour
	start = time.Now()
	if err := acknowledgeReload(f.home, time.Now().Add(time.Hour)); !errors.Is(err, errStoreBusy) {
		t.Fatalf("reminder with a busy store: %v", err)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("clearing the reminder waited %v for the lock", waited)
	}
	if pending, _ := reloadPending(f.home); !pending {
		t.Fatal("the reminder was cleared without the lock")
	}
	lockWait = 300 * time.Millisecond
	if got := listing(t, f.home) + listing(t, f.team); got != before {
		t.Fatalf("something was written without the lock:\n%s", got)
	}

	// Free again: the same approval goes through.
	must(t, held.Close())
	res, err = app.refreshFiles(target, inv.Approved, false)
	if err != nil || res.Updated != 1 || res.Changed != 1 || !res.ConfigOK {
		t.Fatalf("after the lock was free: %+v, %v", res, err)
	}
}
