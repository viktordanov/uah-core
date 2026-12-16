package operation_test

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/viktordanov/uah-core/harness/operation"
)

func TestDecodeShellExit(t *testing.T) {
	current := shellOperationWithState(t, "exit", operation.ShellState{
		Input:  operation.ShellInput{Shell: "/bin/sh", Directory: "/work", Command: "build"},
		Result: &operation.ShellResult{Out: strings.Repeat("x\n", 1<<16), Err: "problem", ExitCode: 23},
	})
	current.Status = operation.StatusCompleted
	input, exit, err := operation.DecodeShellExit(current)
	if err != nil || exit != 23 || input.Command != "build" || input.Directory != "/work" {
		t.Fatalf("exit: %+v, %d, %v", input, exit, err)
	}
	for _, data := range []string{
		`{}`, `{"Result":null}`, `{"Result":{"ExitCode":null}}`, `{"Result":{"Out":"ok"}}`,
		`{"Result":{"exitcode":0}}`, `{"Result":{"ExitCode":"0"}}`, `{"Result":{"ExitCode":0,"ExitCode":1}}`,
		`{"Result":{"ExitCode":0,"Out":{}}}`, `{"Result":{"ExitCode":0,"ErrSize":-1.1}}`,
		`{"Result":{"ExitCode":0},"TerminalError":"interrupted"}`, `{"Input":42,"Result":{"ExitCode":0}}`,
	} {
		current.State = jsontext.Value(data)
		if _, _, err := operation.DecodeShellExit(current); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
	current.State = jsontext.Value(`{"Result":{"ExitCode":0,"Out":null}}`)
	if _, exit, err := operation.DecodeShellExit(current); err != nil || exit != 0 {
		t.Fatalf("explicit success: %d, %v", exit, err)
	}
	current.Status = operation.StatusAwaiting
	if _, _, err := operation.DecodeShellExit(current); err == nil {
		t.Error("accepted a nonterminal operation")
	}
}
