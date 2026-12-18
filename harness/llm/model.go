package llm

import (
	"encoding/json/jsontext"
	"slices"
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleSystem    Role = "system"
	// RoleDeveloper marks instructions from the harness rather than the user,
	// such as the context it prepares for a new session.
	RoleDeveloper Role = "developer"
)

type ItemType string

const (
	ItemMessage    ItemType = "message"
	ItemToolCall   ItemType = "tool_call"
	ItemToolResult ItemType = "tool_result"
	ItemReasoning  ItemType = "reasoning"
	// ItemConfigurationUpdate changes the request's settings from its place
	// in the input on, as Codex's configuration_update item does. The
	// request keeps its own settings, so a change keeps the prompt cache.
	ItemConfigurationUpdate ItemType = "configuration_update"
)

type Item struct {
	ProviderID string
	Type       ItemType
	Data       any
}

type Message struct {
	Role  Role
	Text  string
	Phase string
	// Origin says who wrote the message: a harness component, such as
	// OriginHeartbeat, or what the host stamped on the input it came from
	// (inbox.Input.Origin); empty for the model's text and an unstamped
	// input. A consumer can tell text the harness wrote from text the user
	// sent, whatever their words. It is never sent to a provider and is
	// not part of a prompt-cache key. A log keeps it, and a log written
	// before it existed decodes with it empty. A provider's response never
	// sets it.
	Origin string `json:",omitzero"`
}

// OriginHeartbeat marks the user-role message the context builder writes
// for a heartbeat's reason.
const OriginHeartbeat = "heartbeat"

// Custom marks a call to a custom tool. Its Arguments hold the raw input text
// the model wrote rather than a JSON object.
type ToolCall struct {
	CallID    string
	Name      string
	Arguments string
	Custom    bool `json:",omitzero"`
	Search    bool `json:",omitzero"` // client-executed tool search with JSON arguments
}

type ToolResultKind string

const (
	ToolResultText  ToolResultKind = "text"
	ToolResultImage ToolResultKind = "image"
	// ToolResultTool is one loaded function encoded as JSON (Tool).
	// Only the result of a client-executed search may carry it.
	ToolResultTool ToolResultKind = "tool"
)

type ToolResultOutput struct {
	Kind  ToolResultKind
	Value string
}

type ToolResult struct {
	CallID string
	Output []ToolResultOutput
	// CallType distinguishes overlapping calls with the same ID. Older
	// inputs omit it and use the loaded schemas or input order.
	CallType ToolType `json:",omitzero"`
	// Origin is what the tool's result translator stamped on a finished
	// result, as Message.Origin says who wrote a message; a running
	// placeholder has none. A translator derives it only from the call's
	// persisted operations, so a replay stamps the result again as it was;
	// a result in a model response never keeps one. It is never sent to a
	// provider and is not part of a prompt-cache key.
	Origin string `json:",omitzero"`
}

// Raw is the provider's verbatim reasoning item. A provider may attach state to
// it that the harness cannot reconstruct, such as encrypted reasoning content, so
// adapters replay Raw unchanged instead of re-encoding Summary.
type Reasoning struct {
	Summary []string       `json:",omitzero"`
	Raw     jsontext.Value `json:",omitzero"`
}

// ConfigurationUpdate is the data of an ItemConfigurationUpdate: the effort
// the model reasons at from the item on.
type ConfigurationUpdate struct {
	ReasoningEffort ReasoningEffort
}

type ToolType string

const (
	ToolFunction ToolType = "function"
	ToolHosted   ToolType = "hosted"
	// ToolCustom takes free-form text input instead of JSON arguments. Its
	// calls arrive with ToolCall.Custom set.
	ToolCustom ToolType = "custom"
	// ToolSearch asks the host to select functions for the next request.
	ToolSearch ToolType = "tool_search"
)

type Tool struct {
	Type        ToolType
	Name        string
	Description string
	Parameters  map[string]any
	// Grammar constrains a custom tool's input. Nil leaves it unconstrained text.
	Grammar *ToolGrammar `json:",omitzero"`
}

// ToolGrammar is a grammar the provider samples a custom tool's input from.
type ToolGrammar struct {
	// Syntax is "lark" or "regex".
	Syntax     string
	Definition string
}

type Model struct {
	ID              string
	MaxOutputTokens *int64
	ReasoningEffort ReasoningEffort
	// Verbosity is the Responses API's text.verbosity. Empty leaves it to the
	// provider.
	Verbosity Verbosity
}

type ReasoningEffort string

const (
	ReasoningEffortLow    ReasoningEffort = "low"
	ReasoningEffortMedium ReasoningEffort = "medium"
	ReasoningEffortHigh   ReasoningEffort = "high"
	ReasoningEffortXHigh  ReasoningEffort = "xhigh"
	ReasoningEffortMax    ReasoningEffort = "max"
)

func (effort ReasoningEffort) Valid() bool {
	switch effort {
	case ReasoningEffortLow, ReasoningEffortMedium, ReasoningEffortHigh, ReasoningEffortXHigh, ReasoningEffortMax:
		return true
	default:
		return false
	}
}

type Verbosity string

const (
	VerbosityLow    Verbosity = "low"
	VerbosityMedium Verbosity = "medium"
	VerbosityHigh   Verbosity = "high"
)

func (verbosity Verbosity) Valid() bool {
	switch verbosity {
	case VerbosityLow, VerbosityMedium, VerbosityHigh:
		return true
	default:
		return false
	}
}

type Request struct {
	Model Model
	Input []Item
	Tools []Tool
}

// Effort is the effort the model reasons at for the request: the last
// configuration update's in the input, else the request's.
func (request Request) Effort() ReasoningEffort {
	for _, item := range slices.Backward(request.Input) {
		if update, ok := item.Data.(ConfigurationUpdate); ok && item.Type == ItemConfigurationUpdate {
			return update.ReasoningEffort
		}
	}
	return request.Model.ReasoningEffort
}

// WithoutConfigurationUpdates is the request without its configuration
// updates, for a provider or model that does not take them. It keeps the
// request's effort; Effort is the one the updates set. The input is copied
// only when it has an update.
func (request Request) WithoutConfigurationUpdates() Request {
	if slices.ContainsFunc(request.Input, isConfigurationUpdate) {
		request.Input = slices.DeleteFunc(slices.Clone(request.Input), isConfigurationUpdate)
	}
	return request
}

// CallTypes resolves result types in input order. The zero value tracks
// only nonstandard calls. A coordinator that knows the originating turn
// supplies CallType directly, even when a result finishes out of order.
type CallTypes struct {
	pending map[string]ToolType
	early   map[int]bool // legacy function results preceding a loaded search reply
}

func (c ToolCall) Type() ToolType {
	switch {
	case c.Search:
		return ToolSearch
	case c.Custom:
		return ToolCustom
	default:
		return ToolFunction
	}
}

// Observe returns the type for a call or its result. Walk one input in
// order. A legacy search consumes one reply, never all later results
// with that ID.
func (k *CallTypes) Observe(items []Item, i int) ToolType {
	switch x := items[i].Data.(type) {
	case ToolCall:
		kind := x.Type()
		if kind == ToolFunction {
			delete(k.pending, x.CallID)
		} else {
			if k.pending == nil {
				k.pending = make(map[string]ToolType)
			}
			k.pending[x.CallID] = kind
		}
		return kind
	case ToolResult:
		kind := x.CallType
		if kind == "" {
			kind = k.pending[x.CallID]
		}
		if kind != ToolSearch {
			return kind
		}
		if !searchReply(x) {
			if k.early == nil {
				k.early = beforeSearchReply(items, i)
			}
			if k.early[i] {
				return ToolFunction
			}
		}
		delete(k.pending, x.CallID)
		return ToolSearch
	}
	return ""
}

// Only legacy inputs with ambiguous replies need this one backward pass.
// A loaded schema identifies the actual search reply. Stop at the call
// so later uses of an ID can never reclassify earlier replies.
func beforeSearchReply(items []Item, start int) map[int]bool {
	early := make(map[int]bool)
	loaded := make(map[string]bool)
	for i := len(items) - 1; i >= start; i-- {
		switch x := items[i].Data.(type) {
		case ToolCall:
			delete(loaded, x.CallID)
		case ToolResult:
			if searchReply(x) {
				loaded[x.CallID] = true
			} else if loaded[x.CallID] && x.CallType == "" {
				early[i] = true
			}
		}
	}
	return early
}

func searchReply(r ToolResult) bool {
	return r.CallType == ToolSearch || slices.ContainsFunc(r.Output, func(o ToolResultOutput) bool {
		return o.Kind == ToolResultTool
	})
}

// InputForTools leaves out discovery exchanges when a request offers
// no search tool, as for a summary, advisor or an eager model. The real
// function calls and results remain. The original slice is never changed.
func InputForTools(items []Item, tools []Tool) []Item {
	if slices.ContainsFunc(tools, func(t Tool) bool { return t.Type == ToolSearch }) {
		return items
	}
	start := slices.IndexFunc(items, func(item Item) bool {
		switch x := item.Data.(type) {
		case ToolCall:
			return x.Search
		case ToolResult:
			return x.CallType == ToolSearch
		}
		return false
	})
	if start < 0 {
		return items
	}
	out := make([]Item, 0, len(items))
	out = append(out, items[:start]...)
	var kinds CallTypes
	for i := start; i < len(items); i++ {
		if kinds.Observe(items, i) != ToolSearch {
			out = append(out, items[i])
		}
	}
	return out
}

func isConfigurationUpdate(item Item) bool {
	return item.Type == ItemConfigurationUpdate
}

type StopReason string

const (
	StopComplete        StopReason = "complete"
	StopMaxOutputTokens StopReason = "max_output_tokens"
	StopRefused         StopReason = "refused"
)

type Response struct {
	ID      string
	Stop    StopReason
	Output  []Item `json:",omitzero"`
	Usage   Usage
	Failure *Failure
}

// InputTokens includes CachedInputTokens and CacheWriteInputTokens.
// OutputTokens includes ReasoningTokens.
type Usage struct {
	InputTokens           int64
	CachedInputTokens     int64
	CacheWriteInputTokens int64
	OutputTokens          int64
	ReasoningTokens       int64
	Raw                   jsontext.Value `json:",omitzero"`
}

type Failure struct {
	Code    string
	Message string
}
