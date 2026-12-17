package localfile

import (
	"bytes"
	"encoding/json/jsontext"
	"slices"

	"github.com/viktordanov/uah-core/harness/operation"
)

// A terminal update and the status that reports it can carry the same
// command output. Once both are present and identical, the status can
// supply the private replay copy. Reuse the spare bytes within this decode.
// No operation waits for a match. Missing or late reports replay as usual.
type replayBuffers struct {
	terminal map[operation.ID]*operation.Operation
	free     []jsontext.Value
}

const (
	maxReplayBuffers = 8 // at most 512 KiB of spare space per reader
	minReplayState   = 4 << 10
	maxReplayState   = 64 << 10
)

func (b *replayBuffers) take(line []byte) *recordFields {
	// Only prefill Data when the writer's prefix guarantees an object.
	// Missing data must still decode to nil. All lines use the strict decoder.
	if len(b.free) == 0 || len(line) < minReplayState || !bytes.HasPrefix(line, []byte(`{"type":"operation","data":{`)) {
		return nil
	}
	// The header makes the line longer than its state. Allow some slack
	// when matching sizes. Unmarshal grows the buffer if needed.
	minSize := len(line) - len(line)/8
	for i, buf := range b.free {
		if cap(buf) >= minSize && cap(buf)/2 <= len(line) {
			b.free = slices.Delete(b.free, i, i+1)
			fields := new(recordFields)
			fields.Operation.State = buf[:0]
			return fields
		}
	}
	return nil
}

func shareableTerminalState(op *operation.Operation) bool {
	size := len(op.State)
	return size >= minReplayState && size <= maxReplayState && terminalOperationStatus(op.Status)
}

func (b *replayBuffers) saved(op *operation.Operation) {
	if len(op.State) == 0 {
		op.State = nil // A marker may have received scratch but omitted State.
		return
	}
	if len(b.terminal) == maxReplayBuffers || cap(op.State) > maxReplayState || !shareableTerminalState(op) {
		return
	}
	if b.terminal == nil {
		b.terminal = make(map[operation.ID]*operation.Operation)
	}
	b.terminal[op.ID] = op
}

func (b *replayBuffers) reported(operations []operation.Operation) {
	for _, op := range operations {
		prior := b.terminal[op.ID]
		if prior == nil {
			continue
		}
		delete(b.terminal, op.ID)
		if op.Status != prior.Status || !bytes.Equal(prior.State, op.State) {
			continue
		}
		if len(b.free) < maxReplayBuffers {
			b.free = append(b.free, prior.State)
		}
		prior.State = op.State
	}
}
