//go:build unix

package localfile

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/unix"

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
		"sequence":           func(r *checkpointRecord) { r.Cursor.Sequence++ },
		"unordered":          func(r *checkpointRecord) { r.Index.Offsets[2] = r.Index.Offsets[1] },
		"past end":           func(r *checkpointRecord) { r.Index.Offsets[4] = r.Cursor.Offset },
		"duplicate turn":     func(r *checkpointRecord) { r.Index.Turns[0] = r.Index.Turns[1] },
		"wrong turn":         func(r *checkpointRecord) { r.Index.Responded[0] = r.Cursor.TurnID },
		"unknown call":       func(r *checkpointRecord) { r.Index.Calls[0].Turn = "unknown" },
		"bad operation":      func(r *checkpointRecord) { r.Index.Operations[0].Version = 0 },
		"unknown pending":    func(r *checkpointRecord) { r.Index.Pending[0] = "unknown" },
		"duplicate pending":  func(r *checkpointRecord) { r.Index.Pending = append(r.Index.Pending, r.Index.Pending[0]) },
		"duplicate response": func(r *checkpointRecord) { r.Index.Responded = append(r.Index.Responded, r.Index.Responded[0]) },
		"duplicate call":     func(r *checkpointRecord) { r.Index.Calls = append(r.Index.Calls, r.Index.Calls[0]) },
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

func TestCheckpointRejectsUnsafeSidecars(t *testing.T) {
	for _, kind := range []string{"symlink", "fifo", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			store, _, _ := checkpointSetup(t)
			side := store.checkpointPath(checkpointSession)
			original := side + ".saved"
			mustCheckpoint(t, os.Rename(side, original))
			switch kind {
			case "symlink":
				// Even a target with a fully valid envelope must be ignored.
				mustCheckpoint(t, os.Symlink(original, side))
			case "fifo":
				mustCheckpoint(t, unix.Mkfifo(side, 0600))
			case "oversized":
				mustCheckpoint(t, os.WriteFile(side, nil, 0600))
				mustCheckpoint(t, os.Truncate(side, maxCheckpointBytes+1))
			}
			if kind == "oversized" {
				if _, err := readCheckpointFile(side); err == nil {
					t.Fatal("read an oversized sidecar before decoding")
				}
			}
			read := make(chan error, 1)
			go func() {
				_, err := store.ReadCheckpoint(t.Context(), checkpointSession, "summary")
				read <- err
			}()
			select {
			case err := <-read:
				if err == nil {
					t.Fatal("accepted unsafe sidecar")
				}
			case <-time.After(2 * time.Second):
				// Unblock a regressed FIFO reader before reporting failure.
				if kind == "fifo" {
					if f, err := os.OpenFile(side, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
						_ = f.Close()
					}
				}
				t.Fatal("reading a disposable checkpoint blocked resume")
			}
			resumed, err := store.Resume(t.Context(), checkpointSession)
			mustCheckpoint(t, err)
			if len(resumed.Operations) != 1 {
				t.Fatal("full replay lost an open operation")
			}
		})
	}
}

func TestCheckpointSizeLimitDoesNotReplaceGoodSnapshot(t *testing.T) {
	store, cursor, _ := checkpointSetup(t)
	ctx := t.Context()
	err := store.SaveCheckpoint(ctx, checkpointSession, cursor, "large", func([]sessionstore.Item) (jsontext.Value, error) {
		data := bytes.Repeat([]byte{'x'}, maxCheckpointBytes+1)
		data[0], data[len(data)-1] = '"', '"'
		return data, nil
	})
	if err == nil {
		t.Fatal("accepted oversized projection")
	}
	_, err = store.ReadCheckpoint(ctx, checkpointSession, "summary")
	mustCheckpoint(t, err)
}

func TestCheckpointRejectsLogRedirect(t *testing.T) {
	store, cursor, _ := checkpointSetup(t)
	ctx := t.Context()
	cp, err := store.ReadCheckpoint(ctx, checkpointSession, "summary")
	mustCheckpoint(t, err)
	path := store.sessionPath(checkpointSession)
	saved := path + ".saved"
	mustCheckpoint(t, os.Rename(path, saved))
	mustCheckpoint(t, os.Symlink(saved, path))
	if cp.Current(path) {
		t.Fatal("a link to the original file passed the handoff guard")
	}
	_, err = store.ReadCheckpoint(ctx, checkpointSession, "summary")
	if err == nil {
		t.Fatal("restored from a redirected session")
	}
	if err = store.SaveCheckpoint(ctx, checkpointSession, cursor, "summary", encodeRecovery); err == nil {
		t.Fatal("checkpointed a redirected session")
	}
	if _, err = store.CheckpointItems(ctx, cp, []sessionstore.Sequence{1}); err == nil {
		t.Fatal("read selected records from a redirected session")
	}
	if _, err = store.Resume(ctx, checkpointSession); err == nil {
		t.Fatal("full replay accepted a redirected session")
	}
	if err = store.AppendModelResponse(ctx, checkpointSession, validResponse("turn-2")); err == nil {
		t.Fatal("reused the cached write head on a redirected session")
	}
	st, err := os.Stat(saved)
	mustCheckpoint(t, err)
	if st.Size() != cursor.Offset {
		t.Fatal("the target of the link was changed")
	}
}

func TestCheckpointRejectsSessionPipe(t *testing.T) {
	store, _, _ := checkpointSetup(t)
	path := store.sessionPath(checkpointSession)
	mustCheckpoint(t, os.Rename(path, path+".saved"))
	mustCheckpoint(t, unix.Mkfifo(path, 0600))
	ready := make(chan error, 1)
	go func() {
		_, err := store.ReadCheckpoint(t.Context(), checkpointSession, "summary")
		if err != nil {
			_, err = store.Resume(t.Context(), checkpointSession)
		}
		ready <- err
	}()
	select {
	case err := <-ready:
		if err == nil {
			t.Fatal("accepted a named pipe as a session")
		}
	case <-time.After(2 * time.Second):
		if f, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
		t.Fatal("reading a session blocked on a named pipe")
	}
}
