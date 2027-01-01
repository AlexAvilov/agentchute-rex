package chute

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AlexAvilov/agentchute-rex/internal/ptytest"
)

func updateProbe(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestUpdateProbe$")
	cmd.Env = []string{"CHUTE_TEST_UPDATE_PROBE=" + mode, "GORACE=atexit_sleep_ms=0"}
	return cmd
}

// Drain the master even while the program is exiting. Close on timeout
// also interrupts a blocked foreground program.
func runUpdateProbe(t *testing.T, cmd *exec.Cmd, after, input, want string) {
	t.Helper()
	r, err := ptytest.Shell(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	done := make(chan string, 1)
	go func() {
		var seen bytes.Buffer
		buf := make([]byte, 256)
		for {
			n, err := r.Terminal.Read(buf)
			seen.Write(buf[:n])
			if after != "" && strings.Contains(seen.String(), after) {
				if _, err := r.Terminal.WriteString(input); err != nil {
					done <- err.Error()
					return
				}
				after = ""
			}
			if err != nil {
				break
			}
		}
		done <- seen.String()
	}()
	select {
	case text := <-done:
		code, err := r.Wait()
		if err != nil || code != 0 || !strings.Contains(text, want) {
			t.Fatalf("want %q, output ends in %q (exit %d, %v)", want, text[max(0, len(text)-300):], code, err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("terminal probe did not exit")
	}
}

func TestUpdateAsk(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"yes\n", "true"}, {"Yes\n", "true"}, {"YES\n", "true"}, {"y\n", "false"}, {"no\n", "false"}, {" yes\n", "false"}, {"yes \n", "false"}, {"\x04", "false"}, {"", "false"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			runUpdateProbe(t, updateProbe(t, "ask"), "type yes: ", tc.input, "answer "+tc.want)
		})
	}
	runUpdateProbe(t, updateProbe(t, "long plan"), "type yes: ", "yes\n", "answer true")
	runUpdateProbe(t, updateProbe(t, "ask"), "type yes: ", "no, leave it alone and return\n", "answer false")
	runUpdateProbe(t, updateProbe(t, "early"), "type ahead", "yes\n", "answer false")
}

func TestUpdateTerminal(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writer.WriteString("yes\n")
	writer.Close()
	pipe := updateProbe(t, "reject tty")
	pipe.Stdin = reader
	runUpdateProbe(t, pipe, "", "", "refused")

	master, slave, err := ptytest.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	other := updateProbe(t, "reject tty")
	other.Stdin = slave
	runUpdateProbe(t, other, "", "", "refused")
	runUpdateProbe(t, updateProbe(t, "background"), "", "", "refused")
}

func TestUpdateTerminalMaster(t *testing.T) {
	// Give this session the slave as its controlling terminal but the
	// master of the same pair on stdin. Both report the same group.
	m, s, err := ptytest.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe := updateProbe(t, "reject tty")
	cmd := exec.CommandContext(ctx, probe.Path, probe.Args[1:]...)
	cmd.Env = probe.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = m, s, s
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 1}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	// Drain all output. On macOS a full slave can hold up child exit.
	data, _ := io.ReadAll(m)
	if err := cmd.Wait(); err != nil || !bytes.Contains(data, []byte("refused")) {
		t.Fatalf("%v: %s", err, data)
	}
}
