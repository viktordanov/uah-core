package responsesapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/viktordanov/uah-core/harness/llm"
)

func TestRequestBodyEncodesToolSearch(t *testing.T) {
	body, err := requestBody(llm.Request{
		Model: llm.Model{ID: "gpt-test"},
		Tools: []llm.Tool{{
			Type: llm.ToolSearch, Name: "tool_search", Description: "Search the tools.",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}},
		}},
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Tools []jsontext.Value `json:"tools"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatal(err)
	}
	// The shape Codex sends (create_tool_search_tool).
	want := `{"type":"tool_search","execution":"client","description":"Search the tools.",` +
		`"parameters":{"type":"object","properties":{"query":{"type":"string"}}}}`
	if len(request.Tools) != 1 {
		t.Fatalf("tools = %s", request.Tools)
	}
	assertSameJSON(t, request.Tools[0], want)
}

// TestToolSearchCallReplaysWithItsOutput: a search call, as the ChatGPT
// backend sends it, decodes to a Search call and replays as it came; its
// result replays as a tool_search_output whose tools are deferred
// functions, without the result's text.
func TestToolSearchCallReplaysWithItsOutput(t *testing.T) {
	item := `{"type":"tool_search_call","id":"tsc_1","call_id":"call-1","execution":"client","status":"completed",` +
		`"arguments":{"limit":1,"query":"weather forecast"}}`
	response, err := decodeResponse([]byte(`{"id":"response-1","status":"completed","output":[` + item + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Output) != 1 {
		t.Fatalf("output = %+v", response.Output)
	}
	call, ok := response.Output[0].Data.(llm.ToolCall)
	if !ok || !call.Search || call.Name != "tool_search" || call.CallID != "call-1" || response.Output[0].ProviderID != "tsc_1" {
		t.Fatalf("call = %+v", response.Output[0])
	}
	assertSameJSON(t, jsontext.Value(call.Arguments), `{"limit":1,"query":"weather forecast"}`)

	tool, err := json.Marshal(llm.Tool{
		Type: llm.ToolFunction, Name: "mcp__weather__forecast", Description: "Forecast a city.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "call-1", Output: []llm.ToolResultOutput{
		{Kind: llm.ToolResultText, Value: "Loaded mcp__weather__forecast."},
		{Kind: llm.ToolResultTool, Value: string(tool)},
	}}}
	input, err := requestInput(append(response.Output, result))
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, input[0], item)
	assertSameJSON(t, input[1], `{"type":"tool_search_output","call_id":"call-1","execution":"client","status":"completed","tools":[`+
		`{"type":"function","name":"mcp__weather__forecast","description":"Forecast a city.","defer_loading":true,"strict":false,`+
		`"parameters":{"type":"object","properties":{"city":{"type":"string"}}}}]}`)

	// A failed search loads no tools.
	failed := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "call-1", Output: []llm.ToolResultOutput{
		{Kind: llm.ToolResultText, Value: "Error: the server failed"},
	}}}
	input, err = requestInput(append(response.Output, failed))
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, input[1], `{"type":"tool_search_output","call_id":"call-1","execution":"client","status":"completed","tools":[]}`)
}

// TestToolSearchItemsTheProviderRanAreSkipped: a search the provider ran,
// and its output, are not the harness's calls.
func TestToolSearchItemsTheProviderRanAreSkipped(t *testing.T) {
	response, err := decodeResponse([]byte(`{"id":"response-1","status":"completed","output":[` +
		`{"type":"tool_search_call","id":"tsc_1","call_id":null,"execution":"server","status":"completed","arguments":{"paths":["crm"]}},` +
		`{"type":"tool_search_output","id":"tso_1","call_id":null,"execution":"server","status":"completed","tools":[]},` +
		`{"type":"tool_search_call","id":"tsc_2","call_id":"call-2","execution":"client","status":"in_progress","arguments":{}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Output) != 0 {
		t.Fatalf("output = %+v", response.Output)
	}
}

func TestLoadedToolOutsideASearchResultFails(t *testing.T) {
	_, err := requestInput([]llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "call-1", Name: "Bash", Arguments: `{}`}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "call-1", Output: []llm.ToolResultOutput{
			{Kind: llm.ToolResultTool, Value: `{"Type":"function","Name":"x"}`},
		}}},
	})
	if err == nil || !strings.Contains(err.Error(), "answers no tool search call") {
		t.Fatalf("err = %v", err)
	}
}

func TestSearchOutputCacheAndReusedCallID(t *testing.T) {
	items := []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "same", Name: "tool_search", Search: true, Arguments: "{}"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "same"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "same", Name: "other", Arguments: "{}"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "same"}},
	}
	var cache InputCache
	for _, kind := range []string{"tool_search_output", "function_call_output", "custom_tool_call_output", "tool_search_output"} {
		items[0].Data = llm.ToolCall{CallID: "same", Name: "tool_search", Arguments: "{}",
			Search: kind == "tool_search_output", Custom: kind == "custom_tool_call_output"}
		input, err := cache.encode(items)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(input[1]), kind) || !strings.Contains(string(input[3]), "function_call_output") {
			t.Fatalf("want %s then function: %s", kind, input)
		}
	}
}

func TestLateFunctionResultAfterSearch(t *testing.T) {
	// A request built without explicit result types still has just one
	// search reply. A slow function's late output must survive both paths.
	result := func(text string) llm.Item {
		return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "same",
			Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}}
	}
	items := []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "same", Name: "Bash", Arguments: "{}"}},
		result("running"),
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "same", Name: "tool_search", Search: true, Arguments: "{}"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "same"}},
		result("late reply"),
	}
	var cache InputCache
	for _, view := range [][]llm.Item{items, llm.InputForTools(items, nil)} {
		for _, encode := range []func([]llm.Item) (requestInputItems, error){requestInput, cache.encode, cache.encode} {
			input, err := encode(view)
			if err != nil {
				t.Fatal(err)
			}
			last := string(input[len(input)-1])
			if !strings.Contains(last, "function_call_output") || !strings.Contains(last, "late reply") {
				t.Fatalf("lost late reply: %s", input)
			}
		}
	}
}

func TestLegacySearchAfterLateFunction(t *testing.T) {
	// No CallType in this history. A loaded schema can only belong to the
	// search, even though the earlier function finished first.
	items := []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "same", Name: "Bash", Arguments: "{}"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "same", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "running"}}}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "same", Name: "tool_search", Search: true, Arguments: "{}"}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "same", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "late reply"}}}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "same", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultTool, Value: `{"Type":"function","Name":"docs"}`}}}},
	}
	if eager := llm.InputForTools(items, nil); len(eager) != 3 || !reflect.DeepEqual(eager[2], items[3]) {
		t.Errorf("eager input lost the function reply: %+v", eager)
	}
	var cache InputCache
	// An incomplete prefix still pairs by order. Completing the search
	// must invalidate the cached kind of the preceding result.
	if _, err := cache.encode(items[:4]); err != nil {
		t.Fatal(err)
	}
	for _, encode := range []func([]llm.Item) (requestInputItems, error){requestInput, cache.encode, cache.encode} {
		got, err := encode(items)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got[3]), "late reply") || !strings.Contains(string(got[4]), "tool_search_output") {
			t.Fatalf("wrong result kinds: %s", got)
		}
	}
}

func TestLegacySearchStopsAtReusedID(t *testing.T) {
	search := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "tool_search", Search: true, Arguments: "{}"}}
	empty := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "id"}}
	loaded := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "id", Output: []llm.ToolResultOutput{
		{Kind: llm.ToolResultTool, Value: `{"Type":"function","Name":"docs"}`},
	}}}
	if eager := llm.InputForTools([]llm.Item{search, empty, search, loaded}, nil); len(eager) != 0 {
		t.Fatalf("later search changed an earlier reply: %+v", eager)
	}
}

func TestSearchCacheUsesTheOriginatingCall(t *testing.T) {
	// Identical IDs and payloads, with only the order of completion changing.
	// Reusing cached bytes for the wrong kind would silently lose the text.
	result := func(kind llm.ToolType) llm.Item {
		return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{
			CallID: "id", CallType: kind, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "done"}},
		}}
	}
	items := []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "Bash", Arguments: "{}"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "tool_search", Search: true, Arguments: "{}"}},
		result(llm.ToolFunction), result(llm.ToolSearch),
	}
	var cache InputCache
	for _, fn := range []int{2, 3, 2} {
		got, err := cache.encode(items)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got[fn]), "function_call_output") || !strings.Contains(string(got[5-fn]), "tool_search_output") {
			t.Fatalf("wrong result kinds: %s", got)
		}
		items[2], items[3] = items[3], items[2]
	}
}

func TestMalformedClientSearch(t *testing.T) {
	for _, raw := range []string{`"arguments":{}`, `"arguments":null,"call_id":"c"`, `"arguments":[],"call_id":"c"`} {
		_, err := decodeResponse([]byte(`{"status":"completed","output":[{"type":"tool_search_call","execution":"client","status":"completed",` + raw + `}]}`))
		if err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
