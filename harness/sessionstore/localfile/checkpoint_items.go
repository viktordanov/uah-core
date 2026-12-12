package localfile

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/viktordanov/uah-core/harness/sessionstore"
)

// CheckpointItems loads just the original records a fork will retain.
// The caller supplies a validated checkpoint from ReadCheckpoint. Invalid
// positions, concurrent writes and changed records require full replay.
func (store *Store) CheckpointItems(ctx context.Context, cp *Checkpoint, sequences []sessionstore.Sequence) ([]sessionstore.Item, error) {
	if cp == nil {
		return nil, errors.New("missing checkpoint")
	}
	id := cp.Resume.Snapshot.Session.ID
	if err := validateSessionID(id); err != nil {
		return nil, err
	}
	path := store.sessionPath(id)
	f, info, err := openRegular(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer closeCheckpointReader(f)
	if !cp.matches(info) {
		return nil, errors.New("session changed since checkpoint read")
	}
	r := bufio.NewReader(f)
	items := make([]sessionstore.Item, 0, len(sequences))
	for _, seq := range sequences {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		if seq == 0 || seq > sessionstore.Sequence(len(cp.Index.Offsets)) {
			return nil, fmt.Errorf("sequence %d not in checkpoint", seq)
		}
		at := cp.Index.Offsets[seq-1]
		if at <= 0 || at >= cp.Cursor.Offset {
			return nil, fmt.Errorf("invalid position for sequence %d", seq)
		}
		if _, err := f.Seek(at, io.SeekStart); err != nil {
			return nil, err
		}
		r.Reset(f)
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		var rec recordLine
		if json.Unmarshal(line, &rec) != nil || rec.Type != recordItem || rec.Data == nil || rec.Data.Item.Sequence != seq {
			return nil, fmt.Errorf("checkpoint sequence %d does not match log", seq)
		}
		item := rec.Data.Item
		if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
			status.Operations = rec.Data.Operations
			item.Data = status
		}
		items = append(items, item)
	}
	if !cp.Current(path) {
		return nil, errors.New("session changed during checkpoint read")
	}
	return items, nil
}
