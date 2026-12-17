package sessionstore

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/tool"
)

func TestItemJSONRoundTrip(t *testing.T) {
	recordedAt := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	tests := []Item{
		{Sequence: 1, RecordedAt: recordedAt, Kind: ItemFork, Data: Fork{
			ParentID: "parent", PreviousTurnID: "turn-1",
		}},
		{Sequence: 1, RecordedAt: recordedAt, Kind: ItemInput, Data: inbox.Input{
			ID: "input-1", Kind: inbox.InputExternal,
			Payload: jsontext.Value(`{"message":"hello"}`),
		}},
		{Sequence: 1, RecordedAt: recordedAt, Kind: ItemTurn, Data: session.Turn{ID: "turn-1", Type: session.TurnRegular}},
		{Sequence: 1, RecordedAt: recordedAt, Kind: ItemTurn, Data: session.Turn{ID: "turn-1", Type: session.TurnCompaction}},
		{Sequence: 1, RecordedAt: recordedAt, Kind: ItemTurn, Data: session.Turn{ID: "turn-1", Type: session.TurnRegular, EffortUpdate: llm.ReasoningEffortLow}},
		{Sequence: 1, RecordedAt: recordedAt, Kind: ItemModelResponse, Data: ModelResponse{
			TurnID: "turn-1",
			Response: llm.Response{Output: []llm.Item{{
				Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "hello"},
			}}},
		}},
		{Sequence: 1, RecordedAt: recordedAt, Kind: ItemToolCallStatus, Data: ToolCallStatus{
			TurnID: "turn-1", CallID: "call-1", Status: tool.CallStatus{Error: "in…3 chars truncated…id", ErrorTruncated: true},
			Operations: []operation.Operation{{
				ID: "operation-1", Type: "test", Version: 1, Status: operation.StatusCompleted, MaxOutputLength: 123,
			}},
		}},
	}

	for _, want := range tests {
		t.Run(string(want.Kind), func(t *testing.T) {
			encoded, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			var got Item
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("round trip = %#v, want %#v", got, want)
			}
		})
	}
}

func TestItemJSONPreservesNilResponseOutput(t *testing.T) {
	want := Item{
		Sequence: 1,
		Kind:     ItemModelResponse,
		Data:     ModelResponse{TurnID: "turn-1", Response: llm.Response{}},
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got Item
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %#v, want %#v", got, want)
	}
}

func TestItemJSONRejectsInvalidTagAndData(t *testing.T) {
	invalid := []struct {
		item Item
		want string
	}{
		{item: Item{Kind: ItemFork, Data: session.Turn{}}, want: "sessionstore.Fork"},
		{item: Item{Kind: ItemInput, Data: session.Turn{}}, want: "inbox.Input"},
		{item: Item{Kind: ItemTurn, Data: inbox.Input{}}, want: "session.Turn"},
		{item: Item{Kind: ItemModelResponse, Data: session.Turn{}}, want: "sessionstore.ModelResponse"},
		{item: Item{Kind: ItemToolCallStatus, Data: session.Turn{}}, want: "sessionstore.ToolCallStatus"},
		{item: Item{Kind: "unknown", Data: struct{}{}}, want: `unsupported item kind "unknown"`},
	}
	for _, test := range invalid {
		if _, err := json.Marshal(test.item); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("marshal error = %v, want %q", err, test.want)
		}
	}

	for _, encoded := range []string{
		`null`,
		`{"Kind":[],"Data":{}}`,
		`{"Sequence":[],"Kind":"turn","Data":{}}`,
		`{"Kind":"unknown","Data":{}}`,
		`{"Kind":"fork","Data":[]}`,
		`{"Kind":"input","Data":[]}`,
		`{"Kind":"turn","Data":[]}`,
		`{"Kind":"model_response","Data":[]}`,
		`{"Kind":"tool_call_status","Data":[]}`,
		`{"Kind":"fork","Data":null}`,
		`{"Kind":"input","Data":null}`,
		`{"Kind":"turn","Data":null}`,
		`{"Kind":"model_response","Data":null}`,
		`{"Kind":"tool_call_status","Data":null}`,
	} {
		var item Item
		if err := json.Unmarshal([]byte(encoded), &item); err == nil {
			t.Fatalf("decoded invalid item %s", encoded)
		}
	}
}

// The two envelopes can arrive in either member order. Old callers also
// use the byte-slice methods directly, without a streaming decoder.
func TestNestedItemJSONMemberOrder(t *testing.T) {
	const inner = `{"Text":"ok","Role":"assistant"}`
	for _, msg := range []string{
		`{"Type":"message","Data":` + inner + `}`,
		`{"Data":` + inner + `,"Type":"message"}`,
	} {
		data := `{"TurnID":"t","Response":{"Output":[` + msg + `]}}`
		for _, raw := range []string{
			`{"Kind":"model_response","Data":` + data + `}`,
			`{"Data":` + data + `,"Kind":"model_response"}`,
		} {
			var item Item
			if err := item.UnmarshalJSON([]byte(raw)); err != nil {
				t.Fatal(err)
			}
			got := item.Data.(ModelResponse).Response.Output[0]
			if got.Data != (llm.Message{Role: llm.RoleAssistant, Text: "ok"}) {
				t.Fatalf("nested data = %#v", got.Data)
			}
			want, err := item.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			if encoded, err := json.Marshal(item); err != nil || string(encoded) != string(want) {
				t.Fatalf("streamed = %s (%v), want %s", encoded, err, want)
			}
			var message llm.Item
			if err := message.UnmarshalJSON([]byte(msg)); err != nil || !reflect.DeepEqual(message, got) {
				t.Fatalf("direct message = %#v (%v), want %#v", message, err, got)
			}
		}
	}
}

func TestItemRejectsAbsentOrInvalidDeferredData(t *testing.T) {
	for _, raw := range []string{
		`{"Kind":"turn"}`,
		`{"Data":{},"Kind":"other"}`,
		`{"Data":null,"Kind":"turn"}`,
		`{"Data":{"Response":{"Output":[{"Data":null,"Type":"message"}]}},"Kind":"model_response"}`,
		`{"Kind":"model_response","Data":{"Response":{"Output":[{"Type":"message"}]}}}`,
		`{"Kind":"turn","Data":{},"Data":{}}`,
	} {
		item := Item{Sequence: 99}
		if err := json.Unmarshal([]byte(raw), &item); err == nil || item.Sequence != 99 {
			t.Fatalf("invalid input %s changed destination or had no error: %v", raw, err)
		}
	}
}
