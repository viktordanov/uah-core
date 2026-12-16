package agentrunner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"
)

// The command can finish before its first update reaches the session log.
// A missing acknowledgement is not evidence that the effect never happened.
func TestRunDoesNotRepeatAmbiguousShell(t *testing.T) {
	for _, stage := range []string{"unrecorded", "ready"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			dir, sessions := t.TempDir(), t.TempDir()
			counter := filepath.Join(dir, "counter")
			if err := os.WriteFile(counter, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			store, err := localfile.New(sessions)
			if err != nil {
				t.Fatal(err)
			}
			const id = "interrupted"
			if _, err := store.Create(ctx, id); err != nil {
				t.Fatal(err)
			}
			if err := store.AppendTurn(ctx, id, session.Turn{ID: "turn", Type: session.TurnRegular}); err != nil {
				t.Fatal(err)
			}
			call := llm.ToolCall{CallID: "shell", Name: tool.BashName, Arguments: `{"command":"printf x >> counter"}`}
			if err := store.AppendModelResponse(ctx, id, sessionstore.ModelResponse{
				TurnID: "turn", Response: llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: call}}},
			}); err != nil {
				t.Fatal(err)
			}
			if stage == "ready" {
				spec, err := operation.NewShellSpec(operation.ShellInput{
					Shell: "/bin/sh", Directory: dir, Command: "printf x >> counter",
				}, t.TempDir(), 4096)
				if err != nil {
					t.Fatal(err)
				}
				op := operation.Operation{ID: "op", Type: spec.Type, Version: spec.Version,
					MaxOutputLength: spec.MaxOutputLength, State: spec.State, Status: operation.StatusReady}
				if err := store.AppendToolCallStatus(ctx, id, sessionstore.ToolCallStatus{
					TurnID: "turn", CallID: call.CallID, Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}},
					Operations: []operation.Operation{op},
				}); err != nil {
					t.Fatal(err)
				}
			}

			client := &fakeClient{}
			var outcomes int
			client.respond = func(_ context.Context, req llm.Request) (llm.Response, error) {
				client.calls++
				for _, item := range req.Input {
					if result, ok := item.Data.(llm.ToolResult); ok && result.CallID == call.CallID && len(result.Output) > 0 &&
						strings.Contains(result.Output[0].Value, "outcome is unknown") {
						outcomes++
					}
				}
				return llm.Response{Output: []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "Done."}}}}, nil
			}
			for range 2 {
				err = Run(ctx, []string{"-workspace", dir, "-session-directory", sessions}, func(name string) string {
					if name == llmAPIKeyEnvironment {
						return "secret"
					}
					return ""
				}, func() []string { return nil }, strings.NewReader(`{"session_id":"interrupted","messages":[{"role":"user","content":"check","message_id":"69621f8d-4f4d-49a5-8f7d-3b24fd855c01"}]}`), io.Discard, io.Discard, testConfig(client))
				if err != nil {
					t.Fatal(err)
				}
			}
			if got, err := os.ReadFile(counter); err != nil || string(got) != "x" {
				t.Errorf("effect counter = %q, err = %v, want one effect", got, err)
			}
			if outcomes != 1 || client.calls != 1 {
				t.Errorf("got %d unknown outcomes over %d requests, want one each", outcomes, client.calls)
			}
			if resumed, err := store.Resume(ctx, id); err != nil || len(resumed.Operations) != 0 {
				t.Fatalf("unfinished operations = %d, err = %v", len(resumed.Operations), err)
			}
		})
	}
}
