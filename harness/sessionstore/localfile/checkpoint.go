package localfile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

// Cursor identifies the committed turn whose input the caller summarized.
// Offset is the byte just after that turn's final newline.
type Cursor struct {
	Offset   int64
	Sequence sessionstore.Sequence
	TurnID   session.TurnID
}

// Checkpoint contains a validated, committed prefix and the ordinary
// records appended since. Resume covers both. Data belongs to the host
// and is bound to the exact summary by the caller's key.
type Checkpoint struct {
	Cursor Cursor
	Index  CheckpointIndex
	Data   jsontext.Value
	File   os.FileInfo
	Tail   []sessionstore.Item
	Resume sessionstore.ResumeState
}

const checkpointVersion = 1

// A checkpoint is a disposable optimization. Never let a corrupt sidecar
// allocate in proportion to an arbitrary file size. Large projections
// continue to use full replay.
const maxCheckpointBytes = 8 << 20

type checkpointRecord struct {
	Version int
	Session session.Session
	Source  string
	Digest  string
	Key     string
	Cursor  Cursor
	Index   CheckpointIndex
	Data    jsontext.Value
}

type checkpointEnvelope struct {
	Checksum string
	Record   jsontext.Value
}

func (store *Store) checkpointPath(id session.ID) string {
	return filepath.Join(store.directory, string(id)+".checkpoint.json")
}

func checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// SaveCheckpoint publishes a disposable acceleration file only after the
// host has durably saved a summary. The session log remains authoritative.
// The host supplies the exact offset captured before dispatching that
// request, so even records appended while the summary ran stay in the tail.
func (store *Store) SaveCheckpoint(ctx context.Context, id session.ID, cursor Cursor, key string, encode func([]sessionstore.Item) (jsontext.Value, error)) error {
	if err := validateSessionID(id); err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if cursor.Sequence == 0 || cursor.Offset <= 0 || cursor.TurnID == "" || key == "" || encode == nil {
		return errors.New("incomplete checkpoint boundary")
	}
	file, st, err := openRegular(store.sessionPath(id), os.O_RDONLY)
	if err != nil {
		return err
	}
	defer closeCheckpointReader(file)
	if cursor.Offset > st.Size() || fileIdentity(st) == "" {
		return errors.New("invalid checkpoint source")
	}
	// A summary may have raced a group commit. Its prefix must already
	// be durable before its checkpoint can be made visible.
	if err := file.Sync(); err != nil {
		return err
	}
	h := sha256.New()
	prefix := io.TeeReader(io.LimitReader(file, cursor.Offset), h)
	var offsets []int64
	state, size, err := decodeRecords(prefix, storedState{}, &offsets)
	if err != nil {
		return err
	}
	if size != cursor.Offset || state.Snapshot.Session.ID != id || state.itemSequence != cursor.Sequence || state.latestTurnID != cursor.TurnID ||
		len(state.Items) == 0 || state.Items[len(state.Items)-1].Kind != sessionstore.ItemTurn {
		return errors.New("checkpoint does not end at the supplied turn")
	}
	index, err := state.checkpointIndex()
	if err != nil {
		return err
	}
	index.Offsets = offsets
	data, err := encode(state.Items)
	if err != nil {
		return err
	}
	if len(data) > maxCheckpointBytes {
		return errors.New("checkpoint data exceeds size limit")
	}
	record := checkpointRecord{
		Version: checkpointVersion, Session: state.Snapshot.Session, Source: fileIdentity(st),
		Digest: hex.EncodeToString(h.Sum(nil)), Key: key, Cursor: cursor, Index: index, Data: data,
	}
	body, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode checkpoint: %w", err)
	}
	if len(body) > maxCheckpointBytes {
		return errors.New("checkpoint record exceeds size limit")
	}
	encoded, err := json.Marshal(checkpointEnvelope{Checksum: checksum(body), Record: body})
	if err != nil {
		return fmt.Errorf("seal checkpoint: %w", err)
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if len(encoded) > maxCheckpointBytes {
		return errors.New("sealed checkpoint exceeds size limit")
	}
	return publishFile(store.directory, store.checkpointPath(id), encoded)
}

// ReadCheckpoint returns a cache miss as an error. Call Resume on any
// miss, malformed record, changed prefix or interrupted append. Neither
// this method nor SaveCheckpoint modifies the log or the normal Items view.
func (store *Store) ReadCheckpoint(ctx context.Context, id session.ID, key string) (*Checkpoint, error) {
	if err := validateSessionID(id); err != nil {
		return nil, err
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	record, err := store.readCheckpointRecord(id, key)
	if err != nil {
		return nil, err
	}
	file, st, err := openRegular(store.sessionPath(id), os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer closeCheckpointReader(file)
	cursor := record.Cursor
	if record.Source == "" || fileIdentity(st) != record.Source || st.Size() < cursor.Offset {
		return nil, errors.New("checkpoint log was replaced or truncated")
	}
	// Stream the digest instead of allocating or decoding the prefix.
	// Identity and boundary samples alone miss in-place edits.
	h := sha256.New()
	if _, err = io.CopyN(h, file, cursor.Offset); err != nil {
		return nil, err
	}
	if hex.EncodeToString(h.Sum(nil)) != record.Digest {
		return nil, errors.New("checkpoint history changed")
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	tail := st.Size() - cursor.Offset
	result, err := record.replay(io.LimitReader(file, tail), tail)
	if err != nil {
		return nil, err
	}
	result.File = st
	if !result.Current(store.sessionPath(id)) {
		return nil, errors.New("session changed during checkpoint restore")
	}
	return result, nil
}

// Current must still hold when the caller takes over the append path.
func (c *Checkpoint) Current(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && c.matches(st)
}

func (c *Checkpoint) matches(st os.FileInfo) bool {
	return c != nil && c.File != nil && st.Mode().IsRegular() && os.SameFile(st, c.File) &&
		st.Size() == c.File.Size() && st.ModTime().Equal(c.File.ModTime())
}

func (store *Store) readCheckpointRecord(id session.ID, key string) (checkpointRecord, error) {
	var record checkpointRecord
	data, err := readCheckpointFile(store.checkpointPath(id))
	if err != nil {
		return record, err
	}
	var envelope checkpointEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return record, fmt.Errorf("read checkpoint: %w", err)
	}
	if checksum(envelope.Record) != envelope.Checksum {
		return record, errors.New("checkpoint checksum mismatch")
	}
	if err := json.Unmarshal(envelope.Record, &record); err != nil {
		return record, fmt.Errorf("read checkpoint body: %w", err)
	}
	if record.Version != checkpointVersion || record.Session.ID != id || record.Session.CreatedAt.IsZero() || key == "" || record.Key != key ||
		record.Cursor.Offset <= 0 || record.Cursor.Sequence == 0 || record.Cursor.TurnID == "" {
		return record, errors.New("checkpoint version, summary or session mismatch")
	}
	return record, nil
}

// Open before checking the size, without following a link or blocking on
// a named pipe. Keep the read bounded even if another writer grows the file.
func readCheckpointFile(path string) ([]byte, error) {
	file, info, err := openRegular(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer closeCheckpointReader(file)
	if info.Size() <= 0 || info.Size() > maxCheckpointBytes {
		return nil, errors.New("invalid checkpoint file or size")
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, errors.New("checkpoint changed during read")
	}
	return data, nil
}

// These descriptors never write. Only read and explicit sync errors
// affect whether the checkpoint can be used or published.
func closeCheckpointReader(file *os.File) {
	_ = file.Close()
}
