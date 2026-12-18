package responsesapi

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/viktordanov/uah-core/harness/llm"
)

// InputCache keeps at most one encoded request prefix across adapters.
// The zero value is ready for concurrent use. It retains up to 24 MiB of
// item bytes and 16,384 fixed-size keys, never source items, credentials,
// responses, transport headers or references to a session's history.
type InputCache struct {
	mu      sync.Mutex
	items   []inputKey
	encoded requestInputItems
	epoch   uint64
	// hints is a one-shot slot shared with WebSocket continuations, made
	// by snapshot. prepare gives it to a large, fully keyed request in
	// requestKeys.slot. ReleaseIdleInput stores the idle continuation's
	// idleHint there, and the next prepare takes it with Swap. Clear
	// leaves it alone: a hint holds digests, never item bytes.
	hints *atomic.Pointer[idleHint]
}

const (
	maxInputBytes = 24 << 20
	maxInputItems = 16 << 10
)

// Clear releases all retained input. An encode that started before Clear
// cannot put a previous request back into the cache. A WebSocket can still
// provide the next request with a digest of its continuation.
func (cache *InputCache) Clear() {
	cache.mu.Lock()
	cache.items, cache.encoded = nil, nil
	cache.epoch++
	cache.mu.Unlock()
}

// Take one snapshot before checking an idle hint. A miss can take time
// to detect, and must not adopt a newer epoch if Clear ran in between.
type inputSnapshot struct {
	items   []inputKey
	encoded requestInputItems
	epoch   uint64
	hints   *atomic.Pointer[idleHint]
}

func (cache *InputCache) snapshot() inputSnapshot {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.hints == nil {
		cache.hints = new(atomic.Pointer[idleHint])
	}
	return inputSnapshot{cache.items, cache.encoded, cache.epoch, cache.hints}
}

func (cache *InputCache) encode(items []llm.Item) (requestInputItems, error) {
	if cache == nil {
		return requestInput(items)
	}
	return cache.encodeKeys(items, nil, cache.snapshot())
}

func (cache *InputCache) encodeKeys(items []llm.Item, k *requestKeys, start inputSnapshot) (requestInputItems, error) {
	previous, values := start.items, start.encoded
	var kinds llm.CallTypes
	encoded := make(requestInputItems, len(items))
	keys := make([]inputKey, min(len(items), maxInputItems))
	writer := keyWriter{h: sha256.New()}
	budget := maxInputBytes
	for i, item := range items {
		kind := kinds.Observe(items, i)
		if i < len(keys) && i < len(previous) {
			writer.key(&keys[i], item, kind)
			if keys[i] == previous[i] {
				encoded[i] = values[i]
			}
		}
		if encoded[i] == nil {
			input, err := requestInputItem(item, kind)
			if err != nil {
				return nil, fmt.Errorf("input item %d: %w", i, err)
			}
			encoded[i] = input
		}
		if i < len(keys) {
			budget -= cap(encoded[i])
			if budget < 0 {
				keys = keys[:i]
			} else if i >= len(previous) {
				// For new items, hash only what fits in the cache.
				writer.key(&keys[i], item, kind)
			}
		}
	}
	if k != nil {
		k.keys = keys
		for _, it := range encoded {
			k.bytes += int64(len(it))
		}
	}
	// Both the payload and the cache read an immutable snapshot. Copy the
	// headers only when a subslice would pin items beyond the budget.
	retained := encoded
	if len(keys) < len(encoded) {
		retained = slices.Clone(encoded[:len(keys)])
	}
	cache.store(start.epoch, keys, retained)
	return encoded, nil
}

func (cache *InputCache) store(epoch uint64, keys []inputKey, encoded requestInputItems) {
	cache.mu.Lock()
	if cache.epoch == epoch {
		cache.items, cache.encoded = keys, encoded
	}
	cache.mu.Unlock()
}

type inputKey [sha256.Size]byte

// Length-prefixed fields distinguish adversarial splits of tool inputs.
// A digest avoids retaining a large source slice for a tiny visible item.
type keyWriter struct {
	h      hash.Hash
	length [8]byte
	buf    [4096]byte
}

func (w *keyWriter) text(value string) {
	binary.LittleEndian.PutUint64(w.length[:], uint64(len(value)))
	_, _ = w.h.Write(w.length[:])
	for value != "" {
		n := copy(w.buf[:], value)
		_, _ = w.h.Write(w.buf[:n])
		value = value[n:]
	}
}

func (w *keyWriter) key(out *inputKey, item llm.Item, kind llm.ToolType) {
	w.h.Reset()
	w.text(string(item.Type))
	w.text(item.ProviderID)
	// Include the concrete type as well as item.Type. A malformed item
	// must still reach the encoder's type and argument checks.
	switch data := item.Data.(type) {
	case llm.Message:
		w.text("message")
		w.text(string(data.Role))
		w.text(data.Phase)
		w.text(data.Text)
	case llm.ToolCall:
		if data.Search && data.Custom {
			w.text("invalid")
		} else if data.Search {
			w.text("search")
		} else if data.Custom {
			w.text("custom")
		} else {
			w.text("function")
		}
		w.text(data.CallID)
		w.text(data.Name)
		w.text(data.Arguments)
	case llm.ToolResult:
		switch kind {
		case llm.ToolSearch:
			w.text("search_result")
		case llm.ToolCustom:
			w.text("custom_result")
		default:
			w.text("function_result")
		}
		w.text(data.CallID)
		for _, part := range data.Output {
			w.text(string(part.Kind))
			w.text(part.Value)
		}
	case llm.Reasoning:
		w.text("reasoning")
		_, _ = w.h.Write(data.Raw) // Summary is never used on the wire.
	case llm.ConfigurationUpdate:
		w.text("configuration")
		w.text(string(data.ReasoningEffort))
	}
	w.h.Sum(out[:0])
}
