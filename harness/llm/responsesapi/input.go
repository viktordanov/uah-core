package responsesapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/internal/openaiapi"
)

// Encode the selected variant directly. The generated union setters
// marshal to a temporary document and then decode it back into a raw
// value at every nesting level. A tool result has three such levels.
func requestInputItem(source llm.Item, kinds callKinds) (jsontext.Value, error) {
	switch source.Type {
	case llm.ItemConfigurationUpdate:
		return configurationUpdateItem(source)
	case llm.ItemMessage:
		message, ok := source.Data.(llm.Message)
		if !ok {
			return nil, fmt.Errorf("message item data must be llm.Message, got %T", source.Data)
		}
		return encodeMessage(source.ProviderID, message)
	case llm.ItemToolCall:
		call, ok := source.Data.(llm.ToolCall)
		if !ok {
			return nil, fmt.Errorf("tool_call item data must be llm.ToolCall, got %T", source.Data)
		}
		return encodeToolCall(source.ProviderID, call)
	case llm.ItemToolResult:
		result, ok := source.Data.(llm.ToolResult)
		if !ok {
			return nil, fmt.Errorf("tool_result item data must be llm.ToolResult, got %T", source.Data)
		}
		if kinds[result.CallID] == llm.ToolSearch {
			return encodeSearchOutput(result)
		}
		return encodeOutput(result, kinds[result.CallID] == llm.ToolCustom)
	case llm.ItemReasoning:
		reasoning, ok := source.Data.(llm.Reasoning)
		if !ok {
			return nil, fmt.Errorf("reasoning item data must be llm.Reasoning, got %T", source.Data)
		}
		if len(reasoning.Raw) == 0 {
			return nil, errors.New("reasoning item must carry the provider item in Raw")
		}
		return json.Marshal(reasoning.Raw, json.Deterministic(true))
	default:
		return nil, fmt.Errorf("unsupported input item type %q", source.Type)
	}
}

func encodeMessage(id string, message llm.Message) (jsontext.Value, error) {
	if id == "" {
		// EasyInputMessage accepts invalid UTF-8 in the text, replacing it
		// with U+FFFD. Keep the generated conversion for these plain messages.
		var content openaiapi.EasyInputMessage_Content
		if err := content.FromEasyInputMessageContent0(message.Text); err != nil {
			return nil, err
		}
		converted := openaiapi.EasyInputMessage{Content: content, Role: openaiapi.EasyInputMessageRole(message.Role)}
		if message.Phase != "" {
			phase := openaiapi.MessagePhase(message.Phase)
			converted.Phase = &phase
		}
		return json.Marshal(converted, json.Deterministic(true))
	}
	if message.Role != llm.RoleAssistant {
		return json.Marshal(struct {
			Content []openaiapi.InputTextContent `json:"content"`
			Role    llm.Role                     `json:"role"`
			Type    openaiapi.InputMessageType   `json:"type"`
		}{
			Content: []openaiapi.InputTextContent{{Text: message.Text, Type: openaiapi.InputTextContentTypeInputText}},
			Role:    message.Role, Type: openaiapi.InputMessageTypeMessage,
		}, json.Deterministic(true))
	}
	var parts []openaiapi.OutputTextContent
	if message.Text != "" {
		parts = []openaiapi.OutputTextContent{{
			Annotations: []openaiapi.Annotation{}, Logprobs: []openaiapi.LogProb{},
			Text: message.Text, Type: openaiapi.OutputText,
		}}
	}
	return json.Marshal(struct {
		Content []openaiapi.OutputTextContent `json:"content"`
		ID      string                        `json:"id"`
		Phase   string                        `json:"phase,omitzero"`
		Role    openaiapi.OutputMessageRole   `json:"role"`
		Status  openaiapi.OutputMessageStatus `json:"status"`
		Type    openaiapi.OutputMessageType   `json:"type"`
	}{
		Content: parts, ID: id, Phase: message.Phase, Role: openaiapi.OutputMessageRoleAssistant,
		Status: openaiapi.OutputMessageStatusCompleted, Type: openaiapi.OutputMessageTypeMessage,
	}, json.Deterministic(true))
}

func encodeToolCall(id string, call llm.ToolCall) (jsontext.Value, error) {
	var providerID *string
	if id != "" {
		providerID = &id
	}
	if call.Search {
		return encodeSearchCall(providerID, call)
	}
	if call.Custom {
		return json.Marshal(openaiapi.CustomToolCall{
			CallId: call.CallID, Input: call.Arguments, Name: call.Name, Type: openaiapi.CustomToolCallTypeCustomToolCall, Id: providerID,
		}, json.Deterministic(true))
	}
	arguments, err := requestToolCallArguments(call.Arguments)
	if err != nil {
		return nil, fmt.Errorf("encode tool call %q arguments: %w", call.CallID, err)
	}
	return json.Marshal(openaiapi.FunctionToolCall{
		Arguments: arguments, CallId: call.CallID, Name: call.Name, Type: openaiapi.FunctionCall, Id: providerID,
	}, json.Deterministic(true))
}

func encodeOutput(output llm.ToolResult, custom bool) (jsontext.Value, error) {
	parts := make([]any, len(output.Output))
	for i, part := range output.Output {
		switch part.Kind {
		case llm.ToolResultText:
			parts[i] = openaiapi.InputTextContentParam{Text: part.Value, Type: openaiapi.InputTextContentParamTypeInputText}
		case llm.ToolResultTool:
			return nil, fmt.Errorf("loaded tool answers no tool search call %q", output.CallID)
		case llm.ToolResultImage:
			parts[i] = openaiapi.InputImageContentParamAutoParam{ImageUrl: &part.Value, Type: openaiapi.InputImageContentParamAutoParamTypeInputImage}
		default:
			return nil, fmt.Errorf("unsupported tool result kind %q", part.Kind)
		}
	}
	if custom {
		return marshalOutput(parts, struct {
			CallID string                             `json:"call_id"`
			Output []any                              `json:"output"`
			Type   openaiapi.CustomToolCallOutputType `json:"type"`
		}{output.CallID, parts, openaiapi.CustomToolCallOutputTypeCustomToolCallOutput})
	}
	return marshalOutput(parts, struct {
		CallID string                                    `json:"call_id,omitempty"`
		Output []any                                     `json:"output"`
		Type   openaiapi.FunctionCallOutputItemParamType `json:"type"`
	}{output.CallID, parts, openaiapi.FunctionCallOutputItemParamTypeFunctionCallOutput})
}

func marshalOutput(parts []any, wire any) (jsontext.Value, error) {
	body, err := json.Marshal(wire, json.Deterministic(true))
	if err != nil {
		// Keep the old per-part JSON pointer on invalid UTF-8. Only the
		// exceptional path needs to encode a part on its own.
		for _, part := range parts {
			if _, partErr := json.Marshal(part); partErr != nil {
				return nil, partErr
			}
		}
	}
	return body, err
}
