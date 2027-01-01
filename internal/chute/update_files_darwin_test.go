package chute

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A file that may not be replaced stands in for a kill between the reminder
// and the write of rex.lua: the reminder must already be there.
func TestUpdateReminderComesBeforeTheRulesOnDarwin(t *testing.T) {
	const immutable = 0x2 // UF_IMMUTABLE in <sys/stat.h>
	f := newFixture(t)
	target := updateTarget(t)
	config := filepath.Join(f.home, "rex.lua")
	marker := filepath.Join(f.home, reloadMarker)
	before := read(t, config)
	app := f.app("", io.Discard)
	app.Rules = "new reopen rules"
	must(t, os.Remove(marker))
	must(t, syscall.Chflags(config, immutable))
	t.Cleanup(func() { syscall.Chflags(config, 0) })

	inv, err := app.inventoryForUpdate(target)
	must(t, err)
	res, err := app.refreshFiles(target, inv.Approved, false)
	must(t, err)
	if res.ConfigOK || len(res.Failures) != 1 || read(t, config) != before {
		t.Fatalf("result %+v", res)
	}
	if pending, _ := reloadPending(f.home); !pending {
		t.Fatal("refresh: no reminder before the write of rex.lua")
	}

	must(t, os.Remove(marker))
	if err := app.setup(f.team); err == nil || read(t, config) != before {
		t.Fatalf("init replaced a file that may not be replaced: %v", err)
	}
	if pending, _ := reloadPending(f.home); !pending {
		t.Fatal("init: no reminder before the write of rex.lua")
	}
	entries, err := os.ReadDir(f.home)
	must(t, err)
	for _, entry := range entries {
		if len(entry.Name()) > 5 && entry.Name()[:5] == ".tmp-" {
			t.Errorf("left %q in the home folder", entry.Name())
		}
	}
}
