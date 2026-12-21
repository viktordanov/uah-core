package agentrunner

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
)

func TestRunOmitsPerItemAttributionFromSessionAndEvents(t *testing.T) {
	const raw = `{"input_tokens":1000,"attribution":{"items":{"msg_1":{"input_tokens":42}},"request_fields":{"tools":{"input_tokens":217}}},"cost":0.0042,"other":{"items":9007199254740993}}`
	const want = `{"attribution":{"request_fields":{"tools":{"input_tokens":217}}},"cost":0.0042,"input_tokens":1000,"other":{"items":9007199254740993}}`
	usage := llm.Usage{
		InputTokens: 1000, CachedInputTokens: 123, CacheWriteInputTokens: 4,
		OutputTokens: 70, ReasoningTokens: 11, Raw: jsontext.Value(raw),
	}
	client := &fakeClient{respond: func(context.Context, llm.Request) (llm.Response, error) {
		return llm.Response{Usage: usage, Stop: llm.StopComplete, Output: []llm.Item{{
			Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "done"},
		}}}, nil
	}}
	getenv := func(key string) string {
		if key == llmAPIKeyEnvironment {
			return "secret"
		}
		return ""
	}
	var events bytes.Buffer
	sessions := t.TempDir()
	args := []string{"-workspace", t.TempDir(), "-session-directory", sessions}
	request := strings.NewReader(`{"session_id":"usage","prompt":"hello"}`)
	if err := Run(t.Context(), args, getenv, func() []string { return nil }, request, &events, io.Discard, testConfig(client)); err != nil {
		t.Fatal(err)
	}
	if string(usage.Raw) != raw {
		t.Fatal("modified the provider's raw response")
	}
	store, err := localfile.New(sessions)
	if err != nil {
		t.Fatal(err)
	}
	expected := usage
	expected.Raw = jsontext.Value(want)
	for name, items := range map[string][]sessionstore.Item{
		"session": readLogHistory(t, store, "usage", 10),
		"events":  decodeLogItems(t, events.Bytes()),
	} {
		var got []llm.Usage
		for _, item := range items {
			if response, ok := item.Data.(sessionstore.ModelResponse); ok {
				u := response.Response.Usage
				if err := u.Raw.Format(jsontext.ReorderRawObjects(true)); err != nil {
					t.Fatal(err)
				}
				got = append(got, u)
			}
		}
		if !reflect.DeepEqual(got, []llm.Usage{expected}) {
			t.Errorf("%s usage = %+v, want one %+v", name, got, expected)
		}
	}
}
