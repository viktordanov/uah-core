//go:build darwin || linux

package primitives_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/viktordanov/uah-core/harness/primitives"
)

const processTerminalHelperEnv = "HARNESS_PROCESS_TERMINAL_HELPER"

func TestProcessStartsInSessionOfItsOwn(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	process := startProcessWithAllPipes(ctx, primitives.ProcessStartRequest{
		Source:        "operation-1",
		CorrelationID: "process-1",
		Path:          "/bin/sh",
		Arguments:     []string{"-c", "exec cat"},
	})
	events := process.Events()
	started := receiveProcessEvent(t, events)
	if started.Type != primitives.PrimitiveEventProcessStarted {
		t.Fatalf("started = %#v", started)
	}
	pid := eventResult[primitives.ProcessStartedResult](t, started).PID

	sid, err := unix.Getsid(pid)
	if err != nil {
		t.Fatalf("session of %d: %v", pid, err)
	}
	pgid, err := unix.Getpgid(pid)
	if err != nil {
		t.Fatalf("process group of %d: %v", pid, err)
	}
	if sid != pid || pgid != pid {
		t.Fatalf("pid %d: session = %d, process group = %d, want both %d", pid, sid, pgid, pid)
	}
	ownSID, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	if sid == ownSID {
		t.Fatalf("command shares the caller's session %d", ownSID)
	}

	cancel()
	singleEvent(t, collectEvents(events), primitives.PrimitiveEventCanceled)
}

// TestProcessCannotOpenCallersTerminal runs the test binary as the leader of
// a session whose controlling terminal is a new pty, so that the caller has
// a terminal even when the test runs without one. A command it starts must
// fail to open /dev/tty at once rather than open it and stop at a read in a
// background process group.
func TestProcessCannotOpenCallersTerminal(t *testing.T) {
	master, slave := openTestPTY(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestProcessTerminalHelper$", "-test.v")
	command.Env = append(os.Environ(), processTerminalHelperEnv+"=1")
	command.Stdin = slave
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	runErr := command.Run()
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	if err := master.Close(); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatalf("terminal helper: %v\n%s", runErr, output.String())
	}
	if !strings.Contains(output.String(), "--- PASS: TestProcessTerminalHelper") {
		t.Fatalf("terminal helper did not run:\n%s", output.String())
	}
	for line := range strings.Lines(output.String()) {
		if strings.Contains(line, "open /dev/tty failed") {
			t.Log(strings.TrimSpace(line))
		}
	}
}

func TestProcessTerminalHelper(t *testing.T) {
	if os.Getenv(processTerminalHelperEnv) != "1" {
		return
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("the helper has no controlling terminal: %v", err)
	}
	if err := tty.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	begin := time.Now()
	events := collectEvents(startProcessWithAllPipes(ctx, primitives.ProcessStartRequest{
		Source:        "operation-1",
		CorrelationID: "process-1",
		Path:          "/bin/sh",
		Arguments: []string{
			"-c",
			`exec 3</dev/tty && printf 'opened\n' && read -r line <&3`,
		},
	}).Events())
	elapsed := time.Since(begin)

	last := events[len(events)-1]
	if last.Type != primitives.PrimitiveEventProcessExited {
		t.Fatalf("after %s, last event = %#v, want an exit: the command did not fail at once", elapsed, last)
	}
	var stdout, stderr []byte
	for _, event := range events {
		if event.Type != primitives.PrimitiveEventProcessOutput {
			continue
		}
		output := eventResult[primitives.ProcessOutputResult](t, event)
		if output.Stream == primitives.ProcessStdout {
			stdout = append(stdout, output.Data...)
		} else {
			stderr = append(stderr, output.Data...)
		}
	}
	if exit := eventResult[primitives.ProcessExitResult](t, last); exit.ExitCode == 0 || len(stdout) != 0 {
		t.Fatalf("exit = %#v, stdout = %q, stderr = %q: the command opened /dev/tty", exit, stdout, stderr)
	}
	t.Logf("open /dev/tty failed after %s: %s", elapsed, bytes.TrimSpace(stderr))
}
