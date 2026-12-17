package responsesapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/internal/openaiapi"
)

func prepareRequestBody(
	request llm.Request,
	input requestInputItems,
	promptCacheKey string,
	extensions map[string]jsontext.Value,
) (*requestPayload, error) {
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
		return extendRequestBody(params, input, extensions)
	}
	if len(input) != 0 {
		// A nonempty placeholder keeps omitempty from dropping the field.
		// Its encoder records the insertion point for the input items.
		params.Input = &openaiapi.InputParam{}
	}
	var pos inputPosition
	body, err := json.Marshal(params, json.Deterministic(true), json.WithMarshalers(
		json.MarshalToFunc(func(encoder *jsontext.Encoder, _ openaiapi.InputParam) error {
			return pos.MarshalJSONTo(encoder)
		}),
	))
	if err != nil {
		return nil, fmt.Errorf("encode response request: %w", err)
	}
	return newRequestPayload(body, pos, input)
}

func extendRequestBody(
	params openaiapi.CreateResponse,
	input requestInputItems,
	extensions map[string]jsontext.Value,
) (*requestPayload, error) {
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
	extended, err := json.Marshal(fields, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode response request: %w", err)
	}
	return newRequestPayload(extended, pos, input)
}

// Only requestInputItem produces these validated, deterministic JSON values.
type requestInputItems [][]byte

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

func requestInput(items []llm.Item) (requestInputItems, error) {
	converted := make(requestInputItems, 0, len(items))
	var kinds callKinds
	for index, item := range items {
		kinds.observe(item)
		input, err := requestInputItem(item, kinds)
		if err != nil {
			return nil, fmt.Errorf("input item %d: %w", index, err)
		}
		converted = append(converted, input)
	}
	return converted, nil
}

// Remember nonstandard calls in input order. A later function can
// reuse an ID from an earlier turn without changing that earlier output.
type callKinds map[string]llm.ToolType

func (k *callKinds) observe(item llm.Item) {
	call, ok := item.Data.(llm.ToolCall)
	if !ok {
		return
	}
	if !call.Custom && !call.Search {
		if *k != nil {
			delete(*k, call.CallID)
		}
		return
	}
	if *k == nil {
		*k = make(callKinds)
	}
	if call.Search {
		(*k)[call.CallID] = llm.ToolSearch
	} else {
		(*k)[call.CallID] = llm.ToolCustom
	}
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

func functionTool(source llm.Tool) openaiapi.FunctionTool {
	parameters := source.Parameters
	function := openaiapi.FunctionTool{
		Name: source.Name, Parameters: &parameters,
		// The harness validates the loose schemas external tools supply.
		Strict: new(false), Type: openaiapi.FunctionToolTypeFunction,
	}
	if source.Description != "" {
		description := source.Description
		function.Description = &description
	}
	return function
}

func requestTool(source llm.Tool) (openaiapi.Tool, error) {
	var converted any
	switch source.Type {
	case llm.ToolFunction:
		converted = functionTool(source)
	case llm.ToolSearch:
		if source.Name != string(llm.ToolSearch) {
			return openaiapi.Tool{}, fmt.Errorf("invalid tool search name %q", source.Name)
		}
		converted = openaiapi.ToolSearchToolParam{
			Type: "tool_search", Execution: new(openaiapi.ToolSearchExecutionType("client")),
			Parameters: &source.Parameters, Description: &source.Description,
		}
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
			converted = openaiapi.WebSearchTool{Type: openaiapi.WebSearchToolType(source.Name)}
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
