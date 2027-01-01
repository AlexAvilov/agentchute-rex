package chute

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestUpdateParents(t *testing.T) {
	for _, c := range []struct {
		name, command, exe string
		args               []string
		allowed            bool
	}{
		{"login with unreadable arguments", "/usr/bin/login", "", nil, true},
		{"missing name", "", "/bin/sh", nil, false},
		{"unknown runtime", "node", "", nil, false},
		{"versioned command", "/bin/grok-1.0.122", "", nil, false},
		{"version with platform", "/a path/grok-1.0.122-macos-aarch64", "", nil, false},
		{"versioned executable", "shell", "/a path/claude-2.1", nil, false},
		{"argv0", "x", "", []string{"/bin/agy"}, false},
		{"node module", "node", "", []string{"node", "--require", "x", "codex-1.2.3.js"}, false},
		{"bun", "bun", "", []string{"bun", "run", "grok.js"}, false},
		{"deno", "deno", "", []string{"deno", "run", "npm:@anthropic-ai/claude-code"}, false},
		{"ordinary script argument", "node", "", []string{"node", "tool.js", "codex"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := checkUpdateParents(23, func(pid int) (int, string, launchInfo, error) {
				if pid == 23 {
					return 17, "/bin/zsh", launchInfo{}, nil
				}
				if pid != 17 {
					t.Fatal(pid)
				}
				return 1, c.command, launchInfo{executable: c.exe, args: c.args}, nil
			})
			if (err == nil) != c.allowed {
				t.Fatalf("allowed %v, got %v", c.allowed, err)
			}
		})
	}
	for _, next := range []int{0, 7} {
		if checkUpdateParents(7, func(pid int) (int, string, launchInfo, error) { return next, "sh", launchInfo{}, nil }) == nil {
			t.Fatalf("accepted parent %d", next)
		}
	}
	if nestedAgent("/usr/bin/grok-1.0.122", nil) {
		t.Fatal("changed mail recognition")
	}
}

// The helper always runs in a new process with a private terminal or a pipe.
func TestUpdateProbe(t *testing.T) {
	switch os.Getenv("CHUTE_TEST_UPDATE_PROBE") {
	case "":
		return
	case "pane":
		err := checkPerson()
		switch {
		case err == nil:
			fmt.Println("accepted")
		case errors.Is(err, errUpdatePane):
			fmt.Println("refused")
		case strings.HasPrefix(err.Error(), "Rex could not say what runs in this pane: "):
			fmt.Println("unclear")
		default:
			t.Fatal(err)
		}
	case "background":
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(self, "-test.run=^TestUpdateProbe$")
		cmd.Env = []string{"CHUTE_TEST_UPDATE_PROBE=reject tty"}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := time.AfterFunc(3*time.Second, func() { cmd.Process.Kill() })
		defer stop.Stop()
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	case "reject tty":
		if err := withUpdateTTY(nil); !errors.Is(err, errUpdatePane) {
			t.Fatalf("accepted other input: %v", err)
		}
		fmt.Println("refused")
	case "ask", "early", "long plan":
		if os.Getenv("CHUTE_TEST_UPDATE_PROBE") == "early" {
			fmt.Println("type ahead")
			if ok, err := ttyReady(0, false, time.Now().Add(3*time.Second)); err != nil || !ok {
				t.Fatalf("input not queued: %v", err)
			}
		}
		plan := "plan\n"
		if os.Getenv("CHUTE_TEST_UPDATE_PROBE") == "long plan" {
			plan = strings.Repeat("a team folder\n", 5000)
		}
		yes, err := askUpdate(plan, "type yes: ", 500*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if ready, err := ttyReady(0, false, time.Now().Add(5*time.Millisecond)); err != nil || ready {
			t.Fatalf("left input for the shell: %v", err)
		}
		fmt.Println("answer", yes)
	default:
		t.Fatal("unknown probe")
	}
}

func TestUpdateRexPane(t *testing.T) {
	dir := t.TempDir()
	const script = `#!/bin/sh
[ "$*" = "--autostart=false -S unix:///own block call -s block:test -b block:test process" ] || exit 2
case "$FRONT" in
 self) echo '{"foreground":{"pid":'"$PPID"'}}' ;;
 other) echo '{"foreground":{"pid":2}}' ;;
 missing) echo '{}' ;;
 fail) echo 'target not found' >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ front, block, reply string }{
		{"self", "block:test", "accepted"},
		{"other", "block:test", "refused"},
		{"missing", "block:test", "unclear"},
		{"fail", "block:test", "unclear"},
		{"self", "", "refused"},
	} {
		cmd := updateProbe(t, "pane")
		cmd.Env = append(cmd.Env, "PATH="+dir, "FRONT="+tc.front, "REX_BLOCK="+tc.block,
			"REX_SERVER=unix:///own", "AGENTCHUTE_REX_SERVER=unix:///wrong")
		runUpdateProbe(t, cmd, "", "", tc.reply)
	}
}
