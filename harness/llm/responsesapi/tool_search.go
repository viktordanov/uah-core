package responsesapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/internal/openaiapi"
)

// Only client-executed searches belong in the coordinator. A hosted
// search and its output never authorize a local call.
func searchCall(source openaiapi.OutputItem) (llm.Item, bool, error) {
	call, err := source.AsToolSearchCall()
	if err != nil {
		return llm.Item{}, false, err
	}
	if call.Execution != "client" || call.Status != "completed" {
		return llm.Item{}, false, nil
	}
	if call.CallId == nil || *call.CallId == "" {
		return llm.Item{}, false, fmt.Errorf("tool search has no call ID")
	}
	args, ok := call.Arguments.(map[string]any)
	if !ok {
		return llm.Item{}, false, fmt.Errorf("tool search arguments must be an object")
	}
	arguments, err := json.Marshal(args, json.Deterministic(true))
	if err != nil {
		return llm.Item{}, false, err
	}
	return llm.Item{
		Type: llm.ItemToolCall, ProviderID: call.Id,
		Data: llm.ToolCall{CallID: *call.CallId, Name: string(llm.ToolSearch), Arguments: string(arguments), Search: true},
	}, true, nil
}

func encodeSearchCall(id *string, call llm.ToolCall) (jsontext.Value, error) {
	if call.Name != string(llm.ToolSearch) || call.CallID == "" || call.Custom {
		return nil, fmt.Errorf("invalid tool search call %q", call.CallID)
	}
	var args openaiapi.EmptyModelParam
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || args == nil {
		return nil, fmt.Errorf("invalid tool search arguments for %q", call.CallID)
	}
	return json.Marshal(openaiapi.ToolSearchCallItemParam{
		Type: "tool_search_call", Id: id, CallId: &call.CallID, Arguments: args,
		Execution: new(openaiapi.ToolSearchExecutionType("client")), Status: new(openaiapi.FunctionCallItemStatus("completed")),
	}, json.Deterministic(true))
}

func encodeSearchOutput(result llm.ToolResult) (jsontext.Value, error) {
	// Only functions can be returned by this search. Encoding them
	// directly also avoids re-marshaling every schema through a union.
	output := struct {
		Type      string                   `json:"type"`
		CallID    string                   `json:"call_id"`
		Execution string                   `json:"execution"`
		Status    string                   `json:"status"`
		Tools     []openaiapi.FunctionTool `json:"tools"`
	}{
		Type: "tool_search_output", CallID: result.CallID, Execution: "client", Status: "completed",
		Tools: []openaiapi.FunctionTool{},
	}
	for _, part := range result.Output {
		if part.Kind == llm.ToolResultText {
			continue // local status or diagnostic, not a loaded definition
		}
		var def llm.Tool
		if part.Kind != llm.ToolResultTool || json.Unmarshal([]byte(part.Value), &def) != nil ||
			def.Type != llm.ToolFunction || def.Name == "" {
			return nil, fmt.Errorf("invalid loaded function for search %q", result.CallID)
		}
		function := functionTool(def)
		function.DeferLoading = new(true)
		output.Tools = append(output.Tools, function)
	}
	return json.Marshal(output, json.Deterministic(true))
}
