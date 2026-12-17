package localfile

import (
	"bytes"
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"
)

// Stop before and after each record. A complete operation without a final
// status must survive, even when other calls have already finished.
func TestReplayInterleavedCommandOutputs(t *testing.T) {
	log := emptyLog(t)
	record := func(kind recordType, data any) {
		t.Helper()
		line := mustRecord(t, kind, data)
		log = append(log, line...)
		assertDecodesByType(t, log[:len(log)-1])
		assertDecodesByType(t, log)
	}
	seq := sessionstore.Sequence(1)
	record(recordItem, itemRecord{Item: sessionstore.Item{
		Sequence: seq, RecordedAt: stateUpdatedAt, Kind: sessionstore.ItemTurn,
		Data: session.Turn{ID: "turn-1", Type: session.TurnRegular},
	}})
	report := func(op operation.Operation) {
		t.Helper()
		seq++
		status := sessionstore.ToolCallStatus{
			TurnID: "turn-1", CallID: string(op.ID),
			Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}},
		}
		record(recordItem, itemRecord{
			Item: sessionstore.Item{
				Sequence: seq, RecordedAt: stateUpdatedAt, Kind: sessionstore.ItemToolCallStatus,
				Data: status,
			},
			Operations: []operation.Operation{op},
		})
	}
	save := func(op operation.Operation) {
		t.Helper()
		record(recordOperation, operationRecord{Operation: op})
	}
	result := func(id operation.ID, n int) operation.Operation {
		op := validOperation(id, operation.StatusCompleted)
		op.State = jsontext.Value(`{"out":"` + strings.Repeat(string(id), n) + `"}`)
		return op
	}
	for _, id := range []operation.ID{"a", "b", "c", "d", "e"} {
		report(validOperation(id, operation.StatusReady))
	}
	a, b := result("a", 9000), result("b", 9000)
	save(a)
	save(b)
	report(b)
	report(a)
	recordedA := seq - 1
	save(result("c", 6100))
	report(result("c", 6101)) // a different snapshot must leave the update intact
	marker := validOperation("d", operation.StatusFailed)
	marker.State = nil
	marker.Idempotency = result("d", 6300).State
	save(marker)
	e := result("e", 5100)
	save(e)
	report(validOperation("a", operation.StatusReady)) // expose the latest update again

	state, _, err := decodeLog(log)
	if err != nil {
		t.Fatal(err)
	}
	pending := state.resume().Operations
	if len(pending) != 3 || pending[0].ID != "a" || !bytes.Equal(pending[0].State, a.State) ||
		pending[1].ID != "d" || pending[1].State != nil || !bytes.Equal(pending[1].Idempotency, marker.Idempotency) ||
		pending[2].ID != "e" || !bytes.Equal(pending[2].State, e.State) {
		t.Fatal("wrong unreported operation state after replay")
	}
	// A coordinator editing an unreported operation cannot rewrite history.
	pending[0].State[0] = '!'
	recorded := state.Items[recordedA].Data.(sessionstore.ToolCallStatus).Operations[0]
	if !bytes.Equal(recorded.State, a.State) {
		t.Fatal("unreported result aliases history")
	}
}
