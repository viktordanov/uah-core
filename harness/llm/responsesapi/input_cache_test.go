package responsesapi

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/viktordanov/uah-core/harness/llm"
)

func TestInputCacheDoesNotBorrowMutableState(t *testing.T) {
	items := benchmarkRequest(1).Input
	var cache InputCache
	first, err := cache.encode(items)
	if err != nil {
		t.Fatal(err)
	}
	reasoning := items[2].Data.(llm.Reasoning)
	at := bytes.Index(reasoning.Raw, []byte("gAAAA"))
	if at < 0 {
		t.Fatal("missing encrypted state")
	}
	reasoning.Raw[at] = 'x'
	output := items[4].Data.(llm.ToolResult)
	output.Output[0].Value = "changed in place"
	next, err := cache.encode(items)
	if err != nil {
		t.Fatal(err)
	}
	want, err := requestInput(items)
	if err != nil {
		t.Fatal(err)
	}
	for i := range next {
		if !bytes.Equal(next[i], want[i]) {
			t.Fatalf("item %d changed", i)
		}
	}
	if bytes.Equal(first[2], next[2]) || bytes.Equal(first[4], next[4]) {
		t.Fatal("used stale bytes")
	}
	cache.Clear()
	if cache.items != nil || cache.encoded != nil {
		t.Fatal("clear retained a request")
	}
}

func TestInputCacheBoundsAndConcurrency(t *testing.T) {
	var cache InputCache
	text := strings.Repeat("x", 1<<20)
	items := slices.Repeat([]llm.Item{{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "id", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}}}, 26)
	if _, err := cache.encode(items); err != nil {
		t.Fatal(err)
	}
	bytes := 0
	for _, value := range cache.encoded {
		bytes += cap(value)
	}
	if bytes > maxInputBytes || len(cache.items) >= len(items) || len(cache.items) != len(cache.encoded) {
		t.Fatalf("retained %d bytes in %d items", bytes, len(cache.items))
	}
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() {
			req := benchmarkRequest(i + 1)
			for range 4 {
				if _, err := cache.encode(req.Input); err != nil {
					t.Error(err)
				}
				cache.Clear()
			}
		})
	}
	wg.Wait()
}

func TestInputCacheRejectsMistypedItems(t *testing.T) {
	var cache InputCache
	req := benchmarkRequest(1)
	if _, err := cache.encode(req.Input); err != nil {
		t.Fatal(err)
	}
	req.Input[4].Data = llm.Message{Role: "call_0", Phase: "text", Text: "bad"}
	if _, err := cache.encode(req.Input); err == nil {
		t.Fatal("cached mismatched item type")
	}
}
