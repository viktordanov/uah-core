//go:build unix

package localfile

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"reflect"
	"testing"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

const checkpointSession session.ID = "session-1"

func checkpointSetup(t testing.TB) (*Store, Cursor, sessionstore.ToolCallStatus) {
	t.Helper()
	store, err := New(t.TempDir())
	mustCheckpoint(t, err)
	ctx := t.Context()
	_, err = store.Create(ctx, checkpointSession)
	mustCheckpoint(t, err)
	mustCheckpoint(t, store.AppendInput(ctx, checkpointSession, inbox.Input{ID: "first", Kind: inbox.InputExternal, Payload: jsontext.Value(`"request"`)}))
	mustCheckpoint(t, store.AppendTurn(ctx, checkpointSession, session.Turn{ID: "turn-1", Type: session.TurnRegular}))
	mustCheckpoint(t, store.AppendModelResponse(ctx, checkpointSession, validResponse("turn-1", "call")))
	status := validStatus("turn-1", "call", "cmd")
	status.Operations = []operation.Operation{validOperation("cmd", operation.StatusReady)}
	mustCheckpoint(t, store.AppendToolCallStatus(ctx, checkpointSession, status))
	mustCheckpoint(t, store.AppendTurn(ctx, checkpointSession, session.Turn{ID: "turn-2", PreviousTurnID: "turn-1", Type: session.TurnRegular}))
	st, err := os.Stat(store.sessionPath(checkpointSession))
	mustCheckpoint(t, err)
	cursor := Cursor{Offset: st.Size(), Sequence: 5, TurnID: "turn-2"}
	mustCheckpoint(t, store.SaveCheckpoint(ctx, checkpointSession, cursor, "summary", encodeRecovery))
	return store, cursor, status
}

func encodeRecovery(items []sessionstore.Item) (jsontext.Value, error) {
	return json.Marshal(items[len(items)-1])
}

func mustCheckpoint(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckpointRestoresCommittedTailAndUnreportedOperations(t *testing.T) {
	store, cursor, status := checkpointSetup(t)
	ctx := t.Context()
	check := func(want int) *Checkpoint {
		t.Helper()
		cp, err := store.ReadCheckpoint(ctx, checkpointSession, "summary")
		mustCheckpoint(t, err)
		if cp.Cursor != cursor || !cp.Current(store.sessionPath(checkpointSession)) {
			t.Fatal("cursor no longer current")
		}
		restored, err := store.Resume(ctx, checkpointSession)
		mustCheckpoint(t, err)
		if len(restored.Operations) != want || !reflect.DeepEqual(cp.Resume, restored) {
			t.Fatalf("restored=%+v checkpoint=%+v want %d operations", restored, cp.Resume, want)
		}
		page, err := store.Items(ctx, checkpointSession, cursor.Sequence, 20)
		mustCheckpoint(t, err)
		if !reflect.DeepEqual(cp.Tail, page.Items) {
			t.Fatalf("tail=%+v canonical=%+v", cp.Tail, page.Items)
		}
		return cp
	}
	before := check(1)
	selected, err := store.CheckpointItems(ctx, before, []sessionstore.Sequence{1, 4, 5})
	mustCheckpoint(t, err)
	if len(selected) != 3 || selected[1].Data.(sessionstore.ToolCallStatus).Operations[0].ID != "cmd" {
		t.Fatalf("selected=%+v", selected)
	}
	if _, err = store.CheckpointItems(ctx, before, []sessionstore.Sequence{0}); err == nil {
		t.Fatal("accepted invalid sequence")
	}
	id := checkpointSession
	mustCheckpoint(t, store.AppendInput(ctx, id, inbox.Input{ID: "delta", Kind: inbox.InputDeveloper, Payload: jsontext.Value(`"rules"`)}))
	if before.Current(store.sessionPath(id)) {
		t.Fatal("accepted a stale snapshot")
	}
	mustCheckpoint(t, store.AppendModelResponse(ctx, id, validResponse("turn-2")))
	op := validOperation("cmd", operation.StatusCompleted)
	mustCheckpoint(t, store.SaveOperation(ctx, id, op))
	after := check(1)
	if after.Resume.Operations[0].Status != operation.StatusCompleted || len(after.Resume.ExternalInputIDs) != 2 {
		t.Fatal("lost late terminal operation or inbox ID")
	}
	status.Operations = []operation.Operation{op}
	mustCheckpoint(t, store.AppendToolCallStatus(ctx, id, status))
	check(0)
}

func TestCheckpointCrashAfterTerminalStatus(t *testing.T) {
	store, _, status := checkpointSetup(t)
	ctx := t.Context()
	status.Operations[0].Status = operation.StatusCompleted
	mustCheckpoint(t, store.AppendToolCallStatus(ctx, checkpointSession, status))
	// A crash before the matching operation marker must not resurrect
	// the old ready operation, either with or without a checkpoint.
	cp, err := store.ReadCheckpoint(ctx, checkpointSession, "summary")
	mustCheckpoint(t, err)
	restored, err := store.Resume(ctx, checkpointSession)
	mustCheckpoint(t, err)
	if len(cp.Resume.Operations) != 0 || len(restored.Operations) != 0 {
		t.Fatalf("redispatch after terminal status: checkpoint=%v regular=%v", cp.Resume.Operations, restored.Operations)
	}
}

func TestCheckpointRejectsStaleAndIncompleteHistory(t *testing.T) {
	for _, name := range []string{"key", "interrupted", "checksum", "version", "replaced", "edited", "short", "partial", "bad-sequence", "duplicate-turn"} {
		t.Run(name, func(t *testing.T) {
			store, cursor, _ := checkpointSetup(t)
			ctx := t.Context()
			path := store.sessionPath(checkpointSession)
			side := store.checkpointPath(checkpointSession)
			read := func(p string) []byte { data, err := os.ReadFile(p); mustCheckpoint(t, err); return data }
			write := func(p string, data []byte) { mustCheckpoint(t, os.WriteFile(p, data, 0o600)) }
			original := read(path)
			key := "summary"
			switch name {
			case "key":
				key = "different"
			case "interrupted":
				write(side, read(side)[:20])
			case "checksum":
				write(side, bytes.Replace(read(side), []byte("first"), []byte("xxxxx"), 1))
			case "version":
				record, err := store.readCheckpointRecord(checkpointSession, key)
				mustCheckpoint(t, err)
				record.Version++
				raw, err := json.Marshal(record)
				mustCheckpoint(t, err)
				sealed, err := json.Marshal(checkpointEnvelope{Checksum: checksum(raw), Record: raw})
				mustCheckpoint(t, err)
				write(side, sealed)
			case "replaced":
				mustCheckpoint(t, os.Rename(path, path+".old"))
				write(path, original)
			case "edited":
				write(path, bytes.Replace(original, []byte("request"), []byte("changed"), 1))
			case "short":
				write(path, original[:cursor.Offset-1])
			case "partial":
				write(path, append(original, []byte(`{"Type":`)...))
			case "bad-sequence", "duplicate-turn":
				tail := original[bytes.LastIndexByte(original[:len(original)-1], '\n')+1:]
				if name == "duplicate-turn" {
					tail = bytes.Replace(tail, []byte(`"Sequence":5`), []byte(`"Sequence":6`), 1)
				}
				write(path, append(original, tail...))
			}
			before := read(path)
			if _, err := store.ReadCheckpoint(ctx, checkpointSession, key); err == nil {
				t.Fatal("accepted invalid checkpoint")
			}
			if !bytes.Equal(before, read(path)) {
				t.Fatal("checkpoint changed the log")
			}
			if name != "bad-sequence" && name != "duplicate-turn" {
				_, err := store.Resume(ctx, checkpointSession)
				mustCheckpoint(t, err)
			}
		})
	}
}

func TestCheckpointRejectsInternallyInconsistentIndex(t *testing.T) {
	for name, mutate := range map[string]func(*checkpointRecord){
		"sequence":        func(r *checkpointRecord) { r.Cursor.Sequence++ },
		"unordered":       func(r *checkpointRecord) { r.Index.Offsets[2] = r.Index.Offsets[1] },
		"past end":        func(r *checkpointRecord) { r.Index.Offsets[4] = r.Cursor.Offset },
		"duplicate turn":  func(r *checkpointRecord) { r.Index.Turns[0] = r.Index.Turns[1] },
		"wrong turn":      func(r *checkpointRecord) { r.Index.Responded[0] = r.Cursor.TurnID },
		"unknown call":    func(r *checkpointRecord) { r.Index.Calls[0].Turn = "unknown" },
		"bad operation":   func(r *checkpointRecord) { r.Index.Operations[0].Version = 0 },
		"unknown pending": func(r *checkpointRecord) { r.Index.Pending[0] = "unknown" },
	} {
		t.Run(name, func(t *testing.T) {
			store, _, _ := checkpointSetup(t)
			r, err := store.readCheckpointRecord(checkpointSession, "summary")
			mustCheckpoint(t, err)
			mutate(&r)
			body, err := json.Marshal(r)
			mustCheckpoint(t, err)
			data, err := json.Marshal(checkpointEnvelope{Checksum: checksum(body), Record: body})
			mustCheckpoint(t, err)
			mustCheckpoint(t, os.WriteFile(store.checkpointPath(checkpointSession), data, 0o600))
			if _, err := store.ReadCheckpoint(t.Context(), checkpointSession, "summary"); err == nil {
				t.Fatal("accepted inconsistent checkpoint")
			}
			_, err = store.Resume(t.Context(), checkpointSession)
			mustCheckpoint(t, err)
		})
	}
}

func TestCheckpointRejectsCursorThatIsNotATurn(t *testing.T) {
	store, cursor, _ := checkpointSetup(t)
	ctx := t.Context()
	mustCheckpoint(t, store.AppendModelResponse(ctx, checkpointSession, validResponse("turn-2")))
	st, err := os.Stat(store.sessionPath(checkpointSession))
	mustCheckpoint(t, err)
	cursor.Offset = st.Size()
	cursor.Sequence++
	if err := store.SaveCheckpoint(ctx, checkpointSession, cursor, "invalid", encodeRecovery); err == nil {
		t.Fatal("saved at model response")
	}
	_, err = store.ReadCheckpoint(ctx, checkpointSession, "summary")
	mustCheckpoint(t, err)
}
