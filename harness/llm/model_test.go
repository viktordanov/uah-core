package llm

import (
	"reflect"
	"testing"
)

func update(effort ReasoningEffort) Item {
	return Item{Type: ItemConfigurationUpdate, Data: ConfigurationUpdate{ReasoningEffort: effort}}
}

func TestRequestEffort(t *testing.T) {
	user := Item{Type: ItemMessage, Data: Message{Role: RoleUser, Text: "hi"}}
	request := Request{Model: Model{ID: "m", ReasoningEffort: ReasoningEffortHigh}, Input: []Item{user}}
	if got := request.Effort(); got != ReasoningEffortHigh {
		t.Fatalf("Effort() without updates = %q, want the request's", got)
	}
	request.Input = []Item{user, update(ReasoningEffortLow), user, update(ReasoningEffortMedium), user}
	if got := request.Effort(); got != ReasoningEffortMedium {
		t.Fatalf("Effort() = %q, want the last update's", got)
	}
}

func TestRequestWithoutConfigurationUpdates(t *testing.T) {
	user := Item{Type: ItemMessage, Data: Message{Role: RoleUser, Text: "hi"}}
	request := Request{
		Model: Model{ID: "m", ReasoningEffort: ReasoningEffortHigh},
		Input: []Item{user, update(ReasoningEffortLow), user},
	}
	got := request.WithoutConfigurationUpdates()
	want := Request{Model: Model{ID: "m", ReasoningEffort: ReasoningEffortHigh}, Input: []Item{user, user}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("WithoutConfigurationUpdates() = %#v, want %#v", got, want)
	}
	if request.Input[1].Type != ItemConfigurationUpdate {
		t.Fatal("WithoutConfigurationUpdates changed the request's input")
	}

	plain := Request{Model: Model{ReasoningEffort: ReasoningEffortHigh}, Input: []Item{user}}
	if got := plain.WithoutConfigurationUpdates(); !reflect.DeepEqual(got, plain) {
		t.Fatalf("WithoutConfigurationUpdates() without updates = %#v, want the request", got)
	}
}

func TestInputForTools(t *testing.T) {
	items := []Item{
		{Type: ItemMessage, Data: Message{Text: "prompt"}},
		{Type: ItemToolCall, Data: ToolCall{CallID: "a", Search: true}},
		{Type: ItemToolCall, Data: ToolCall{CallID: "b"}},
		{Type: ItemToolResult, Data: ToolResult{CallID: "a"}},
		{Type: ItemToolResult, Data: ToolResult{CallID: "b"}},
		{Type: ItemToolCall, Data: ToolCall{CallID: "a", Name: "mcp__test__read"}},
		{Type: ItemToolResult, Data: ToolResult{CallID: "a"}},
	}
	got := InputForTools(items, nil)
	if len(got) != 5 || got[1].Data.(ToolCall).CallID != "b" || got[4].Data.(ToolResult).CallID != "a" {
		t.Fatalf("wrong eager history: %+v", got)
	}
	if all := InputForTools(items, []Tool{{Type: ToolSearch}}); len(all) != len(items) || !all[1].Data.(ToolCall).Search {
		t.Fatalf("changed original history: %+v", all)
	}
}
