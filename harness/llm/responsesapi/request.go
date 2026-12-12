package responsesapi

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/internal/openaiapi"
)

func requestBody(request llm.Request, promptCacheKey string, extensions map[string]jsontext.Value) ([]byte, error) {
	input, err := requestInput(request.Input)
	if err != nil {
		return nil, err
	}
	return encodeRequestBody(request, input, promptCacheKey, extensions)
}

func encodeRequestBody(
	request llm.Request,
	input requestInputItems,
	promptCacheKey string,
	extensions map[string]jsontext.Value,
) ([]byte, error) {
	tools, err := requestTools(request.Tools)
	if err != nil {
		return nil, err
	}

	var model openaiapi.ModelIdsResponses
	if err := model.FromModelIdsResponses1(openaiapi.ModelIdsResponses1(request.Model.ID)); err != nil {
		return nil, fmt.Errorf("encode model: %w", err)
	}
	store := false
	include := []openaiapi.IncludeEnum{openaiapi.ReasoningEncryptedContent}
	params := openaiapi.CreateResponse{
		Model:   &model,
		Store:   &store,
		Stream:  new(true),
		Include: &include,
	}
	if promptCacheKey != "" {
		params.PromptCacheKey = &promptCacheKey
	}
	if request.Model.MaxOutputTokens != nil {
		maxOutputTokens := int(*request.Model.MaxOutputTokens)
		params.MaxOutputTokens = &maxOutputTokens
	}
	if request.Model.ReasoningEffort != "" {
		if !request.Model.ReasoningEffort.Valid() {
			return nil, fmt.Errorf("unsupported reasoning effort %q", request.Model.ReasoningEffort)
		}
		effort := openaiapi.ReasoningEffort(request.Model.ReasoningEffort)
		summary := openaiapi.ReasoningSummaryAuto
		params.Reasoning = &openaiapi.Reasoning{
			Effort:  &effort,
			Summary: &summary,
		}
	}
	if request.Model.Verbosity != "" {
		if !request.Model.Verbosity.Valid() {
			return nil, fmt.Errorf("unsupported verbosity %q", request.Model.Verbosity)
		}
		verbosity := openaiapi.Verbosity(request.Model.Verbosity)
		params.Text = &openaiapi.ResponseTextParam{Verbosity: &verbosity}
	}
	if len(tools) != 0 {
		params.Tools = &tools
	}
	if len(extensions) != 0 {
		return extendRequestBody(params, input, tools, extensions)
	}
	if len(input) != 0 {
		// The placeholder is encoded from the items directly, so the history
		// is not copied into an intermediate union value first.
		params.Input = &openaiapi.InputParam{}
	}
	var pos inputPosition
	body := requestBuffer(input, tools)
	if err := json.MarshalWrite(body, params, json.Deterministic(true), json.WithMarshalers(
		json.MarshalToFunc(func(encoder *jsontext.Encoder, _ openaiapi.InputParam) error {
			return pos.MarshalJSONTo(encoder)
		}),
	)); err != nil {
		return nil, fmt.Errorf("encode response request: %w", err)
	}
	return input.fill(body.Bytes(), pos)
}

func extendRequestBody(
	params openaiapi.CreateResponse,
	input requestInputItems,
	tools openaiapi.ToolsArray,
	extensions map[string]jsontext.Value,
) ([]byte, error) {
	body, err := json.Marshal(params, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode response request: %w", err)
	}
	var standard map[string]jsontext.Value
	if err := json.Unmarshal(body, &standard); err != nil {
		return nil, fmt.Errorf("decode response request: %w", err)
	}
	fields := make(map[string]any, len(standard)+1+len(extensions))
	for name, value := range standard {
		fields[name] = value
	}
	var pos inputPosition
	if len(input) != 0 {
		fields["input"] = &pos
	}
	for name, value := range extensions {
		if _, standard := fields[name]; standard {
			return nil, fmt.Errorf("request extension %q overrides a Responses API field", name)
		}
		if !value.IsValid() {
			return nil, fmt.Errorf("request extension %q is not valid JSON", name)
		}
		fields[name] = value
	}
	extended := requestBuffer(input, tools)
	if err := json.MarshalWrite(extended, fields, json.Deterministic(true)); err != nil {
		return nil, fmt.Errorf("encode response request: %w", err)
	}
	return input.fill(extended.Bytes(), pos)
}

// requestInputItems holds validated, deterministic JSON from
// requestInputItem only. The encoder writes the request envelope once,
// including a one-item array at the actual input field. The sentinel
// keeps omitempty from dropping it. Filling
// that array avoids parsing the already encoded history a second time.
type requestInputItems []jsontext.Value

type inputPosition int

func (pos *inputPosition) MarshalJSONTo(enc *jsontext.Encoder) error {
	if err := enc.WriteToken(jsontext.BeginArray); err != nil {
		return err
	}
	*pos = inputPosition(enc.OutputOffset())
	if err := enc.WriteToken(jsontext.Int(0)); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.EndArray)
}

func (items requestInputItems) fill(body []byte, pos inputPosition) ([]byte, error) {
	if len(items) == 0 {
		return body, nil
	}
	if pos <= 0 || int(pos)+1 >= len(body) || body[pos-1] != '[' || body[pos] != '0' || body[pos+1] != ']' {
		return nil, errors.New("missing request input array")
	}
	extra := len(items) - 2 // separators, less the sentinel
	for _, item := range items {
		extra += len(item)
	}
	end := len(body)
	body = slices.Grow(body, extra)[:end+extra]
	start := int(pos)
	copy(body[start+extra+1:], body[start+1:end])
	for i, item := range items {
		if i != 0 {
			body[start] = ','
			start++
		}
		start += copy(body[start:], item)
	}
	return body, nil
}

// requestBuffer returns an empty buffer that holds the request without
// growing, since a large history would otherwise be copied each time the
// buffer grows.
func requestBuffer(input requestInputItems, tools openaiapi.ToolsArray) *bytes.Buffer {
	size, history := 4<<10, 0
	for _, item := range input {
		history += len(item) + len(",")
	}
	for _, tool := range tools {
		encoded, _ := tool.MarshalJSON()
		size += len(encoded) + len(",")
	}
	// An encoder writing to a bytes.Buffer grows it whenever less than a
	// quarter of the written length remains available.
	return bytes.NewBuffer(make([]byte, 0, history+size+size/4))
}

func requestInput(items []llm.Item) (requestInputItems, error) {
	converted := make(requestInputItems, 0, len(items))
	custom := customCalls(items)
	for index, item := range items {
		input, err := requestInputItem(item, custom)
		if err != nil {
			return nil, fmt.Errorf("input item %d: %w", index, err)
		}
		converted = append(converted, input)
	}
	return converted, nil
}

// customCalls returns the call IDs of the custom tool calls in items. The wire
// pairs a custom tool call with a custom_tool_call_output, so a tool result is
// encoded by the kind of the call it answers.
func customCalls(items []llm.Item) map[string]bool {
	var custom map[string]bool
	for _, item := range items {
		if call, ok := item.Data.(llm.ToolCall); ok && call.Custom {
			if custom == nil {
				custom = make(map[string]bool)
			}
			custom[call.CallID] = true
		}
	}
	return custom
}

// configurationUpdateItem encodes an update as Codex sends it, which the
// generated API types do not describe:
// {"type":"configuration_update","reasoning":{"effort":"low"}}.
func configurationUpdateItem(source llm.Item) (jsontext.Value, error) {
	update, ok := source.Data.(llm.ConfigurationUpdate)
	if !ok {
		return nil, fmt.Errorf("configuration update item data must be llm.ConfigurationUpdate, got %T", source.Data)
	}
	if !update.ReasoningEffort.Valid() {
		return nil, fmt.Errorf("configuration update has unsupported reasoning effort %q", update.ReasoningEffort)
	}
	type reasoning struct {
		Effort llm.ReasoningEffort `json:"effort"`
	}
	return json.Marshal(struct {
		Type      string    `json:"type"`
		Reasoning reasoning `json:"reasoning"`
	}{Type: string(llm.ItemConfigurationUpdate), Reasoning: reasoning{Effort: update.ReasoningEffort}})
}

func requestToolCallArguments(arguments string) (string, error) {
	value := jsontext.Value(arguments)
	if value.Kind() == jsontext.KindBeginObject && value.IsValid() {
		return arguments, nil
	}
	// Providers may reject their own malformed calls in history. Keep the raw
	// arguments visible alongside the tool error in a replayable JSON object.
	encoded, err := json.Marshal(struct {
		InvalidArguments string `json:"invalid_arguments"`
	}{InvalidArguments: arguments})
	return string(encoded), err
}

func requestTools(source []llm.Tool) (openaiapi.ToolsArray, error) {
	tools := make(openaiapi.ToolsArray, 0, len(source))
	for index, source := range source {
		tool, err := requestTool(source)
		if err != nil {
			return nil, fmt.Errorf("tool %d: %w", index, err)
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

func requestTool(source llm.Tool) (openaiapi.Tool, error) {
	var converted any
	switch source.Type {
	case llm.ToolFunction:
		parameters := source.Parameters
		// The wire requires the field. The harness validates tool calls itself, and provider
		// schema enforcement would reject the loose schemas that external tools contribute.
		strict := false
		function := openaiapi.FunctionTool{
			Name:       source.Name,
			Parameters: &parameters,
			Strict:     &strict,
			Type:       openaiapi.FunctionToolTypeFunction,
		}
		if source.Description != "" {
			description := source.Description
			function.Description = &description
		}
		converted = function
	case llm.ToolCustom:
		custom := openaiapi.CustomToolParam{
			Name: source.Name,
			Type: openaiapi.CustomToolParamTypeCustom,
		}
		if source.Description != "" {
			description := source.Description
			custom.Description = &description
		}
		if source.Grammar != nil {
			// FromCustomGrammarFormatParam would overwrite the type with the
			// generated discriminator mapping, which names the Go type.
			var format openaiapi.CustomToolParam_Format
			if err := setUnion(&format, openaiapi.CustomGrammarFormatParam{
				Definition: source.Grammar.Definition,
				Syntax:     openaiapi.GrammarSyntax1(source.Grammar.Syntax),
				Type:       openaiapi.Grammar,
			}); err != nil {
				return openaiapi.Tool{}, err
			}
			custom.Format = &format
		}
		converted = custom
	case llm.ToolHosted:
		switch source.Name {
		case "web_search":
			converted = openaiapi.WebSearchTool{Type: openaiapi.WebSearch}
		default:
			return openaiapi.Tool{}, fmt.Errorf("unsupported hosted tool name %q", source.Name)
		}
	default:
		return openaiapi.Tool{}, fmt.Errorf("unsupported tool type %q", source.Type)
	}

	var tool openaiapi.Tool
	if err := setUnion(&tool, converted); err != nil {
		return openaiapi.Tool{}, err
	}
	return tool, nil
}

func setUnion(destination json.Unmarshaler, source any) error {
	body, err := json.Marshal(source, json.Deterministic(true))
	if err != nil {
		return err
	}
	return destination.UnmarshalJSON(body)
}
