package coordinator

import (
	"errors"
	"reflect"
	"testing"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"
)

// Restart after zero, one or both interruption records were committed.
// Completed siblings and a waiting operation must keep their own statuses.
func TestCoordinatorUnrecordedBatch(t *testing.T) {
	const reason = "interrupted before status"
	call := func(id, name string) llm.Item {
		return llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: id, Name: name, Arguments: "{}"}}
	}
	response := sessionstore.ModelResponse{TurnID: "turn", Response: llm.Response{Output: []llm.Item{
		call("z", tool.BashName), call("done", tool.BashName), call("waiting", tool.BashName), call("a", "missing-tool"),
	}}}
	waiting := sessionstore.ToolCallStatus{
		TurnID: "turn", CallID: "waiting", Status: tool.CallStatus{WaitingFor: []operation.ID{"op"}},
		Operations: []operation.Operation{{ID: "op", Status: operation.StatusAwaiting}},
	}
	interrupted := []sessionstore.ToolCallStatus{
		{TurnID: "turn", CallID: "a", Status: tool.CallStatus{Error: reason}},
		{TurnID: "turn", CallID: "z", Status: tool.CallStatus{Error: reason}},
	}
	var expected llm.Request
	for written := range len(interrupted) + 1 {
		store := emptyFakeStore()
		store.items = []sessionstore.Item{
			storedItem(1, sessionstore.ItemTurn, session.Turn{ID: "turn", Type: session.TurnRegular}),
			storedItem(2, sessionstore.ItemModelResponse, response),
			storedItem(3, sessionstore.ItemToolCallStatus, sessionstore.ToolCallStatus{TurnID: "turn", CallID: "done"}),
			storedItem(4, sessionstore.ItemToolCallStatus, waiting),
		}
		for i, status := range interrupted[:written] {
			store.items = append(store.items, storedItem(sessionstore.Sequence(i+5), sessionstore.ItemToolCallStatus, status))
		}
		translator := &submittingTranslator{}
		registry := tool.NewRegistry(tool.StaticTranslators{Bash: translator}, tool.BashName)
		builder := contextbuilder.NewBuilder()
		current := newTestCoordinator(store, newTestInbox(t), newFakeOperationManager(), builder, registry)
		current.dependencies.UnrecordedCallError = reason
		if err := current.restore(t.Context()); err != nil {
			t.Fatal(err)
		}
		statuses, err := current.resumeToolCalls(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(translator.calls) != 0 || !reflect.DeepEqual(store.appendedStatuses, statuses) ||
			len(statuses) != len(interrupted)-written || len(statuses) > 0 && !reflect.DeepEqual(statuses, interrupted[written:]) {
			t.Fatalf("after %d writes: translated=%v, recorded=%+v, returned=%+v", written, translator.calls, store.appendedStatuses, statuses)
		}
		key := toolCallKey{turnID: "turn", callID: "waiting"}
		if len(current.state.toolCalls) != 1 || !reflect.DeepEqual(current.state.toolCalls[key].status, &waiting.Status) {
			t.Fatalf("open calls=%+v", current.state.toolCalls)
		}
		built, err := builder.Build()
		if err != nil {
			t.Fatal(err)
		}
		if written == 0 {
			expected = built.Request
		} else if !reflect.DeepEqual(expected, built.Request) {
			t.Fatalf("model input changed after restarting at status %d", written)
		}
	}
}

func TestCoordinatorUnrecordedCallErrors(t *testing.T) {
	for _, step := range []string{"result", "append"} {
		t.Run(step, func(t *testing.T) {
			store := emptyFakeStore()
			store.items = []sessionstore.Item{
				storedItem(1, sessionstore.ItemTurn, session.Turn{ID: "turn", Type: session.TurnRegular}),
				storedItem(2, sessionstore.ItemModelResponse, sessionstore.ModelResponse{
					TurnID: "turn", Response: llm.Response{Output: []llm.Item{
						{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "call", Name: tool.BashName}},
					}},
				}),
			}
			failure := errors.New("injected " + step + " failure")
			var translator tool.Translator = &submittingTranslator{}
			if step == "append" {
				store.appendStatusErr = failure
			} else {
				translator = failingResultTranslator{err: failure}
			}
			registry := tool.NewRegistry(tool.StaticTranslators{Bash: translator}, tool.BashName)
			manager := newFakeOperationManager()
			current := newTestCoordinator(store, newTestInbox(t), manager, contextbuilder.NewBuilder(), registry)
			current.dependencies.UnrecordedCallError = "interrupted"
			if err := current.Run(t.Context()); !errors.Is(err, failure) {
				t.Fatalf("Run error = %v, want %v", err, failure)
			}
			if len(manager.adds) != 0 || len(store.appendedTurns) != 0 {
				t.Fatal("resumed past the failed recovery")
			}
		})
	}
}
