package contextbuilder

import (
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/tool"
)

// ToolCallRunningPayload is the result a running call shows until it completes.
const ToolCallRunningPayload = "Tool call is still running. Its result arrives in a later turn: continue with independent work, or end your turn to wait for it."

//go:embed prompts/preamble.md
var preambleFile string

var preamble = strings.TrimSpace(preambleFile)

type builder struct {
	request         llm.Request
	preamble        string
	systemPrompt    string
	committedPrefix []llm.Item
	stagedSuffix    []llm.Item
	search          bool
}

var _ Builder = (*builder)(nil)

func NewBuilder(skills ...tool.Skill) Builder {
	currentPreamble := preamble
	if skillPrompt := formatSkillsForPrompt(skills); skillPrompt != "" {
		currentPreamble += "\n\n" + skillPrompt
	}
	current := &builder{preamble: currentPreamble, committedPrefix: make([]llm.Item, 1)}
	current.SetSystemPrompt("")
	return current
}

// AddExternalInput adds a user message, or a developer message for an
// InputDeveloper input.
func (current *builder) AddExternalInput(input inbox.Input) error {
	role := llm.RoleUser
	switch input.Kind {
	case inbox.InputExternal:
	case inbox.InputDeveloper:
		role = llm.RoleDeveloper
	default:
		return fmt.Errorf(
			"external input %q has input kind %q",
			input.ID,
			input.Kind,
		)
	}

	var text string
	if err := json.Unmarshal(input.Payload, &text); err != nil {
		return fmt.Errorf("decode external input %q: %w", input.ID, err)
	}
	current.stagedSuffix = append(current.stagedSuffix, llm.Item{
		Type: llm.ItemMessage,
		Data: llm.Message{Role: role, Text: text, Origin: input.Origin},
	})
	return nil
}

func (current *builder) SetModel(model llm.Model) {
	current.request.Model = model
}

func (current *builder) AddControlMessage(request inbox.ControlMessage) {
	switch request.Mode {
	case inbox.UpdateSettings:
		settings := request.Parameters.(inbox.Settings)
		current.request.Model.ReasoningEffort = settings.ReasoningEffort
	case inbox.Heartbeat:
		current.stagedSuffix = append(current.stagedSuffix, llm.Item{
			Type: llm.ItemMessage,
			Data: llm.Message{Role: llm.RoleUser, Text: request.Reason, Origin: llm.OriginHeartbeat},
		})
	}
}

func (current *builder) SetSystemPrompt(prompt string) {
	current.systemPrompt = prompt
	current.committedPrefix[0] = llm.Item{Type: llm.ItemMessage, Data: llm.Message{
		Role: llm.RoleSystem,
		Text: strings.TrimSpace(current.preamble + "\n\n" + current.systemPrompt),
	}}
}

func (current *builder) AddModelResponse(response llm.Response) {
	// Responses precede results staged while the model was running. If
	// this is the first search, identify those earlier function results
	// before a reused call ID can pair them with the new search.
	if !current.search && slices.ContainsFunc(response.Output, isSearchCall) {
		current.search = true
		for i, item := range current.stagedSuffix {
			if r, ok := item.Data.(llm.ToolResult); ok && r.CallType == "" {
				r.CallType = llm.ToolFunction
				current.stagedSuffix[i].Data = r
			}
		}
	}
	current.committedPrefix = append(current.committedPrefix, response.Output...)
}

func isSearchCall(item llm.Item) bool {
	call, ok := item.Data.(llm.ToolCall)
	return ok && call.Search
}

func (current *builder) AddReasoning(reasoning llm.Reasoning) {
	current.stagedSuffix = append(current.stagedSuffix, llm.Item{
		Type: llm.ItemReasoning,
		Data: reasoning,
	})
}

func (current *builder) AddTool(tool llm.Tool) {
	current.request.Tools = append(current.request.Tools, tool)
}

func (current *builder) AddToolResult(
	callID string,
	payload []llm.ToolResultOutput,
	running bool,
) {
	current.AddResult(llm.ToolResult{CallID: callID, Output: payload}, running)
}

func (current *builder) AddResult(result llm.ToolResult, running bool) {
	// Keep ordinary function histories byte-compatible.
	if !current.search && result.CallType == llm.ToolFunction {
		result.CallType = ""
	}
	runningOutput := []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: ToolCallRunningPayload}}
	if running {
		result.Output, result.Origin = runningOutput, ""
	}
	current.stagedSuffix = slices.DeleteFunc(current.stagedSuffix, func(item llm.Item) bool {
		if item.Type != llm.ItemToolResult {
			return false
		}
		prior := item.Data.(llm.ToolResult)
		return prior.CallID == result.CallID && prior.CallType == result.CallType && slices.Equal(prior.Output, runningOutput)
	})
	current.stagedSuffix = append(current.stagedSuffix, llm.Item{
		Type: llm.ItemToolResult,
		Data: result,
	})
}

func (current *builder) AddConfigurationUpdate(effort llm.ReasoningEffort) {
	current.stagedSuffix = append(current.stagedSuffix, llm.Item{
		Type: llm.ItemConfigurationUpdate,
		Data: llm.ConfigurationUpdate{ReasoningEffort: effort},
	})
}

func (current *builder) Commit() {
	current.committedPrefix = append(current.committedPrefix, current.stagedSuffix...)
	current.stagedSuffix = nil
}

func (current *builder) Build() (Result, error) {
	request := current.request
	input := make([]llm.Item, 0, len(current.committedPrefix)+len(current.stagedSuffix))
	input = append(input, current.committedPrefix...)
	request.Input = append(input, current.stagedSuffix...)
	request.Tools = append([]llm.Tool(nil), request.Tools...)
	return Result{Request: request}, nil
}
