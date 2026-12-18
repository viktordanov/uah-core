package responsesapi

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/viktordanov/uah-core/harness/llm"
)

// Idle sockets can drop all item bytes and still vouch for a validated input.
// The source sum uses the same keys as InputCache. The wire digest is what
// the connection saw after encoding. Neither retains a source item.
type idleHint struct {
	source inputKey
	wire   inputDigest
	bytes  int64 // item bytes only, excluding commas
}

// requestKeys is handed from the encoder to the socket, never to the server.
// A separate slot keeps a continuation from retaining the entire cache.
type requestKeys struct {
	slot  *atomic.Pointer[idleHint]
	keys  []inputKey
	bytes int64
	hint  *idleHint // replaces keys when a completed request drops its input
}

func (k *requestKeys) compact(digest *inputDigest) {
	if k.slot != nil && len(k.keys) == digest.count {
		k.hint = &idleHint{source: sourceSum(k.keys), wire: *digest, bytes: k.bytes}
	}
	k.keys = nil
}

func sourceSum(keys []inputKey) (sum inputKey) {
	h := sha256.New()
	for i := range keys {
		h.Write(keys[i][:])
	}
	h.Sum(sum[:0])
	return sum
}

// pendingInput lives only as long as this request. A full HTTP request or
// a retry can need its bytes after Respond returns, so freeze mutable parts.
type pendingInput struct {
	hint  *idleHint
	items []llm.Item
}

// Freeze mutable reasoning in its wire representation. A second request
// can reuse these items while filling the rest of the ordinary cache.
func (cache *InputCache) freezeInput(items []llm.Item, input requestInputItems, keys []inputKey, epoch uint64) ([]llm.Item, error) {
	frozen := slices.Clone(items)
	var sparse requestInputItems
	budget := maxInputBytes
	for i, item := range frozen {
		switch data := item.Data.(type) {
		case llm.Reasoning:
			raw := input[i] // already encoded in the new suffix
			if raw == nil {
				var err error
				raw, err = requestInputItem(item, "")
				if err != nil {
					return nil, fmt.Errorf("input item %d: %w", i, err)
				}
			}
			if sparse == nil {
				sparse = make(requestInputItems, len(items))
			}
			sparse[i] = raw
			budget -= cap(raw)
			data.Raw = raw
			data.Summary = nil
			frozen[i].Data = data
		case llm.ToolResult:
			data.Output = slices.Clone(data.Output)
			frozen[i].Data = data
		}
	}
	if sparse != nil && budget >= 0 {
		cache.store(epoch, keys, sparse)
	}
	return frozen, nil
}

// Each reader fills its own prefix slots. The suffix and frozen reasoning
// already contain validated wire bytes shared with the original request.
func (p *pendingInput) full(partial requestInputItems) (requestInputItems, error) {
	full := slices.Clone(partial)
	var kinds llm.CallTypes
	for i, item := range p.items[:p.hint.wire.count] {
		kind := kinds.Observe(p.items, i)
		if data, ok := item.Data.(llm.Reasoning); ok {
			full[i] = data.Raw
			continue
		}
		input, err := requestInputItem(item, kind)
		if err != nil {
			return nil, fmt.Errorf("input item %d: %w", i, err)
		}
		full[i] = input
	}
	return full, nil
}

// Verify the resolved tool type as well as each item. A newly appended tool
// search reply can disambiguate a legacy result earlier in the history.
func (cache *InputCache) prepare(items []llm.Item) (requestInputItems, requestKeys, *pendingInput, error) {
	start := cache.snapshot()
	var keys requestKeys
	// Consume once. Only the next explicit idle release can rearm it.
	// A move to HTTP or an unrelated session restores ordinary caching.
	if hint := start.hints.Swap(nil); hint != nil && len(items) >= hint.wire.count && len(items) <= maxInputItems {
		in, err := resumeInput(items, hint, &keys)
		if err != nil {
			return nil, keys, nil, err
		}
		if in != nil {
			keys.slot = start.hints
			frozen, err := cache.freezeInput(items, in, keys.keys, start.epoch)
			if err != nil {
				return nil, keys, nil, err
			}
			return in, keys, &pendingInput{hint, frozen}, nil
		}
	}
	in, err := cache.encodeKeys(items, &keys, start)
	// Small requests use the regular encoder. Require keys for every item,
	// including the last one if the cache reached its retention budget.
	if len(keys.keys) == len(items) && keys.bytes >= 1<<20 {
		keys.slot = start.hints
	} else {
		keys = requestKeys{}
	}
	return in, keys, nil, err
}

func resumeInput(items []llm.Item, hint *idleHint, k *requestKeys) (requestInputItems, error) {
	n := hint.wire.count
	var kinds llm.CallTypes
	writer := keyWriter{h: sha256.New()}
	keys := make([]inputKey, len(items))
	for i := range n {
		writer.key(&keys[i], items[i], kinds.Observe(items, i))
	}
	if sourceSum(keys[:n]) != hint.source {
		return nil, nil
	}
	input := make(requestInputItems, len(items))
	size := hint.bytes
	for i := n; i < len(items); i++ {
		kind := kinds.Observe(items, i)
		val, err := requestInputItem(items[i], kind)
		if err != nil {
			return nil, fmt.Errorf("input item %d: %w", i, err)
		}
		writer.key(&keys[i], items[i], kind)
		input[i] = val
		size += int64(len(val))
	}
	k.keys, k.bytes = keys, size
	return input, nil
}
