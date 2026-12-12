package coordinator

import (
	"encoding/json/v2"
	"reflect"
	"testing"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

func TestRecoveryReplaysLateCallsOnce(t *testing.T) {
	store, registry := independentToolCalls(t, 2)
	ctx := t.Context()
	appendItem := func(kind sessionstore.ItemKind, data any) {
		store.items = append(store.items, storedItem(sessionstore.Sequence(len(store.items)+1), kind, data))
	}
	appendItem(sessionstore.ItemInput, externalEvent(t, 0, "question", "while running"))
	appendItem(sessionstore.ItemTurn, session.Turn{ID: "next", Type: session.TurnRegular, PreviousTurnID: "turn-1"})
	boundary, err := Reconstruct(ctx, store.items, contextbuilder.NewBuilder(), registry)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(boundary)
	if err != nil {
		t.Fatal(err)
	}
	var seed Recovery
	if err = json.Unmarshal(raw, &seed); err != nil {
		t.Fatal(err)
	}
	if len(seed.Calls) != 2 || seed.Pending != 1 || seed.After != 6 {
		t.Fatalf("boundary=%+v", seed)
	}
	appendItem(sessionstore.ItemModelResponse, sessionstore.ModelResponse{TurnID: "next", Response: textResponse("Waiting.")})
	appendItem(sessionstore.ItemInput, externalEvent(t, 0, "another", "late question"))
	for i := range 2 {
		status := store.items[i+2].Data.(sessionstore.ToolCallStatus)
		done := status.Operations[0]
		done.Status = operation.StatusCompleted
		status.Operations = []operation.Operation{done}
		appendItem(sessionstore.ItemToolCallStatus, status)
	}
	store.resume.Operations = nil
	restore := func(seed *Recovery) llm.Request {
		ops := newFakeOperationManager()
		current := newTestCoordinator(store, newTestInbox(t), ops, contextbuilder.NewBuilder(), registry)
		current.dependencies.Recovery = seed
		store.itemRequests = nil
		if err := current.restore(ctx); err != nil {
			t.Fatal(err)
		}
		if seed != nil && store.itemRequests[0].After != seed.After {
			t.Fatal("read the prefix again")
		}
		if calls, err := current.scheduleToolCalls(ctx); err != nil || len(calls) != 0 {
			t.Fatalf("scheduled calls=%v err=%v", calls, err)
		}
		if err := current.dispatchOperationsToManager(); err != nil {
			t.Fatal(err)
		}
		if len(ops.adds) != 0 || current.pendingInputs() != 3 {
			t.Fatalf("dispatches=%+v pending=%d", ops.adds, current.pendingInputs())
		}
		built, err := current.dependencies.ContextBuilder.Build()
		if err != nil {
			t.Fatal(err)
		}
		assertCompletedResults(t, built.Request, 2)
		return built.Request
	}
	if !reflect.DeepEqual(restore(nil), restore(&seed)) {
		t.Fatal("request changed across recovery")
	}
}

func TestRecoveryRejectsUnknownTranslation(t *testing.T) {
	store, registry := independentToolCalls(t, 1)
	store.items[2] = storedItem(3, sessionstore.ItemTurn, session.Turn{ID: "next", Type: session.TurnRegular, PreviousTurnID: "turn-1"})
	if _, err := Reconstruct(t.Context(), store.items, contextbuilder.NewBuilder(), registry); err == nil {
		t.Fatal("lost untranslated call")
	}
}
