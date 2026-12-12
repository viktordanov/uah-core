package responsesapi

import (
	"errors"
	"fmt"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/internal/openaiapi"
)

// These original union conversions are the reference used by
// TestRequestBodyMatchesLegacyEncoding.
func requestItem(source llm.Item, custom map[string]bool) (openaiapi.Item, error) {
	var item openaiapi.Item
	switch source.Type {
	case llm.ItemMessage:
		message, ok := source.Data.(llm.Message)
		if !ok {
			return item, fmt.Errorf("message item data must be llm.Message, got %T", source.Data)
		}
		if message.Role != llm.RoleAssistant {
			var content openaiapi.InputContent
			if err := setUnion(&content, openaiapi.InputTextContent{
				Text: message.Text,
				Type: openaiapi.InputTextContentTypeInputText,
			}); err != nil {
				return item, err
			}
			messageType := openaiapi.InputMessageTypeMessage
			converted := openaiapi.InputMessage{
				Content: []openaiapi.InputContent{content},
				Role:    openaiapi.InputMessageRole(message.Role),
				Type:    &messageType,
			}
			if err := setUnion(&item, converted); err != nil {
				return item, err
			}
			return item, nil
		}
		content, err := requestOutputMessageContent(message)
		if err != nil {
			return item, err
		}
		converted := openaiapi.OutputMessage{
			Content: content,
			Id:      source.ProviderID,
			Role:    openaiapi.OutputMessageRoleAssistant,
			Status:  openaiapi.OutputMessageStatusCompleted,
			Type:    openaiapi.OutputMessageTypeMessage,
		}
		if message.Phase != "" {
			phase := openaiapi.MessagePhase(message.Phase)
			converted.Phase = &phase
		}
		if err := setUnion(&item, converted); err != nil {
			return item, err
		}
	case llm.ItemToolCall:
		call, ok := source.Data.(llm.ToolCall)
		if !ok {
			return item, fmt.Errorf("tool_call item data must be llm.ToolCall, got %T", source.Data)
		}
		if call.Custom {
			converted := openaiapi.CustomToolCall{
				CallId: call.CallID,
				Input:  call.Arguments,
				Name:   call.Name,
				Type:   openaiapi.CustomToolCallTypeCustomToolCall,
			}
			if source.ProviderID != "" {
				converted.Id = &source.ProviderID
			}
			if err := setUnion(&item, converted); err != nil {
				return item, err
			}
			break
		}
		arguments, err := requestToolCallArguments(call.Arguments)
		if err != nil {
			return item, fmt.Errorf("encode tool call %q arguments: %w", call.CallID, err)
		}
		converted := openaiapi.FunctionToolCall{
			Arguments: arguments,
			CallId:    call.CallID,
			Name:      call.Name,
			Type:      openaiapi.FunctionCall,
		}
		if source.ProviderID != "" {
			converted.Id = &source.ProviderID
		}
		if err := setUnion(&item, converted); err != nil {
			return item, err
		}
	case llm.ItemToolResult:
		output, ok := source.Data.(llm.ToolResult)
		if !ok {
			return item, fmt.Errorf("tool_result item data must be llm.ToolResult, got %T", source.Data)
		}
		contents := make(openaiapi.FunctionCallOutputItemParamOutput1, len(output.Output))
		for i, part := range output.Output {
			var content any
			switch part.Kind {
			case llm.ToolResultText:
				content = openaiapi.InputTextContentParam{
					Text: part.Value,
					Type: openaiapi.InputTextContentParamTypeInputText,
				}
			case llm.ToolResultImage:
				content = openaiapi.InputImageContentParamAutoParam{
					ImageUrl: &part.Value,
					Type:     openaiapi.InputImageContentParamAutoParamTypeInputImage,
				}
			default:
				return item, fmt.Errorf("unsupported tool result kind %q", part.Kind)
			}
			if err := setUnion(&contents[i], content); err != nil {
				return item, err
			}
		}
		if custom[output.CallID] {
			var value openaiapi.CustomToolCallOutput_Output
			if err := setUnion(&value, contents); err != nil {
				return item, err
			}
			converted := openaiapi.CustomToolCallOutput{
				CallId: output.CallID,
				Output: value,
				Type:   openaiapi.CustomToolCallOutputTypeCustomToolCallOutput,
			}
			if err := setUnion(&item, converted); err != nil {
				return item, err
			}
			break
		}
		var value openaiapi.FunctionCallOutputItemParam_Output
		if err := setUnion(&value, contents); err != nil {
			return item, err
		}
		converted := openaiapi.FunctionCallOutputItemParam{
			CallId: &output.CallID,
			Output: value,
			Type:   openaiapi.FunctionCallOutputItemParamTypeFunctionCallOutput,
		}
		if err := setUnion(&item, converted); err != nil {
			return item, err
		}
	case llm.ItemReasoning:
		reasoning, ok := source.Data.(llm.Reasoning)
		if !ok {
			return item, fmt.Errorf("reasoning item data must be llm.Reasoning, got %T", source.Data)
		}
		if len(reasoning.Raw) == 0 {
			return item, errors.New("reasoning item must carry the provider item in Raw")
		}
		if err := setUnion(&item, reasoning.Raw); err != nil {
			return item, err
		}
	default:
		return item, fmt.Errorf("unsupported input item type %q", source.Type)
	}
	return item, nil
}

func requestOutputMessageContent(message llm.Message) ([]openaiapi.OutputMessageContent, error) {
	content := make([]openaiapi.OutputMessageContent, 0, 1)
	if message.Text != "" {
		var part openaiapi.OutputMessageContent
		if err := setUnion(&part, openaiapi.OutputTextContent{
			Annotations: []openaiapi.Annotation{},
			Logprobs:    []openaiapi.LogProb{},
			Text:        message.Text,
			Type:        openaiapi.OutputText,
		}); err != nil {
			return nil, err
		}
		content = append(content, part)
	}
	return content, nil
}
