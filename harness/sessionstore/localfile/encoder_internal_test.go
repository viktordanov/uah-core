package localfile

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"testing"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"
)

func TestLogEncoderMatchesStoredLines(t *testing.T) {
	op := validOperation("op-1", operation.StatusReady)
	op.State = jsontext.Value("{\n  \"path\": \"one\\ntwo\"\n}")
	status := sessionstore.ToolCallStatus{
		TurnID: "turn", CallID: "call", Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}},
		Operations: []operation.Operation{op},
	}
	item := sessionstore.Item{Sequence: 4, RecordedAt: stateUpdatedAt, Kind: sessionstore.ItemToolCallStatus, Data: status}
	var got, want bytes.Buffer
	enc := NewLogEncoder(&got)
	if err := enc.WriteItem(item); err != nil {
		t.Fatal(err)
	}
	if len(item.Data.(sessionstore.ToolCallStatus).Operations) != 1 {
		t.Fatal("writing the item removed its operations")
	}
	update := op
	update.Status = operation.StatusCompleted
	if err := enc.WriteOperation(update); err != nil {
		t.Fatal(err)
	}

	// v2 JSONL put the status and operation list side by side and
	// encoded the payload separately before wrapping it in a record.
	status.Operations = nil
	item.Data = status
	legacy := func(kind recordType, record any) {
		t.Helper()
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		line, err := json.Marshal(logRecord{Type: kind, Data: data})
		if err != nil {
			t.Fatal(err)
		}
		want.Write(line)
		want.WriteByte('\n')
	}
	legacy(recordItem, itemRecord{Item: item, Operations: []operation.Operation{op}})
	legacy(recordOperation, operationRecord{Operation: update})
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Fatalf("got %s, want %s", got.Bytes(), want.Bytes())
	}
}

func TestPublishHistoryFailureLeavesOriginalIntact(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const id = "target"
	if _, err := store.Create(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	path := store.sessionPath(id)
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Fail after several buffers of valid records have reached the staging file.
	state := testState(t, id, 100)
	state.Items[len(state.Items)-1].Sequence++
	if err := store.publishInitialState(state); err == nil {
		t.Fatal("published incomplete history")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("previous log changed, err = %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("unexpected files after failed publish: %v, err = %v", files, err)
	}
}
