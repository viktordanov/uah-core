package localfile

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

// CheckpointIndex retains validation keys, inbox deduplication and
// unfinished work. Completed operation outputs do not belong in it.
type CheckpointIndex struct {
	Offsets    []int64 // position of each committed item, for selective fork reads
	Turns      []session.TurnID
	Responded  []session.TurnID
	Calls      []RecordedCall
	Operations []operation.Operation
	Pending    []operation.ID
	InputIDs   []inbox.ID
}

// RecordedCall identifies an already translated call, including calls
// still waiting on one or more operations.
type RecordedCall struct {
	Turn session.TurnID
	ID   string
}

func (state storedState) checkpointIndex() (CheckpointIndex, error) {
	if len(state.turns) != len(state.ownedTurns) {
		return CheckpointIndex{}, errors.New("inherited session requires complete replay")
	}
	resumed := state.resume()
	index := CheckpointIndex{
		Turns:      slices.Sorted(maps.Keys(state.turns)),
		Responded:  slices.Sorted(maps.Keys(state.respondedTurns)),
		InputIDs:   resumed.ExternalInputIDs,
		Operations: slices.Clone(state.Operations),
	}
	for key := range state.toolCallStatuses {
		index.Calls = append(index.Calls, RecordedCall{Turn: key.turnID, ID: key.callID})
	}
	pending := make(map[operation.ID]bool, len(resumed.Operations))
	for _, op := range resumed.Operations {
		index.Pending = append(index.Pending, op.ID)
		pending[op.ID] = true
	}
	for i, op := range index.Operations {
		if !pending[op.ID] {
			index.Operations[i].State = nil
			index.Operations[i].Idempotency = nil
		}
	}
	return index, nil
}

func (r checkpointRecord) validOffsets() bool {
	if sessionstore.Sequence(len(r.Index.Offsets)) != r.Cursor.Sequence {
		return false
	}
	var previous int64
	for _, at := range r.Index.Offsets {
		if at <= previous || at >= r.Cursor.Offset {
			return false
		}
		previous = at
	}
	return true
}

func (r checkpointRecord) replay(tail io.Reader, size int64) (*Checkpoint, error) {
	if !r.validOffsets() {
		return nil, errors.New("checkpoint index and cursor disagree")
	}
	state := newStoredState(r.Session.ID, r.Session.CreatedAt)
	state.itemSequence, state.latestTurnID = r.Cursor.Sequence, r.Cursor.TurnID
	for _, id := range r.Index.Turns {
		if _, ok := state.turns[id]; ok || id == "" {
			return nil, errors.New("invalid or duplicate checkpoint turn")
		}
		state.turns[id] = struct{}{}
		state.ownedTurns[id] = struct{}{}
	}
	if _, ok := state.turns[r.Cursor.TurnID]; !ok {
		return nil, errors.New("checkpoint turn missing from index")
	}
	for _, id := range r.Index.Responded {
		if _, ok := state.turns[id]; !ok || id == r.Cursor.TurnID {
			return nil, errors.New("checkpoint response has an invalid turn")
		}
		state.respondedTurns[id] = struct{}{}
	}
	for _, c := range r.Index.Calls {
		if _, ok := state.turns[c.Turn]; !ok || c.ID == "" {
			return nil, errors.New("checkpoint call has an invalid turn or ID")
		}
		state.toolCallStatuses[toolCallStatusKey{turnID: c.Turn, callID: c.ID}] = struct{}{}
	}
	state.Operations = slices.Clone(r.Index.Operations)
	for i, op := range state.Operations {
		if err := validateOperation(op); err != nil {
			return nil, fmt.Errorf("invalid checkpoint operation: %w", err)
		}
		if _, ok := state.operationPositions[op.ID]; ok {
			return nil, errors.New("duplicate checkpoint operation")
		}
		state.operationPositions[op.ID] = i
	}
	pending := make(map[operation.ID]struct{}, len(r.Index.Pending))
	for _, id := range r.Index.Pending {
		if _, ok := state.operationPositions[id]; !ok {
			return nil, errors.New("outstanding operation missing from checkpoint")
		}
		pending[id] = struct{}{}
	}
	state, n, err := decodeRecords(tail, state, nil)
	if err != nil {
		return nil, fmt.Errorf("checkpoint tail: %w", err)
	}
	if n != size {
		return nil, errors.New("incomplete checkpoint tail")
	}
	return &Checkpoint{
		Cursor: r.Cursor, Index: r.Index, Data: r.Data, Tail: state.Items,
		Resume: state.resumeAfter(slices.Clip(r.Index.InputIDs), pending),
	}, nil
}
