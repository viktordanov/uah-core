package coordinator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"
)

// Recovery is a committed request boundary. Input excludes the system
// prompt, which the new builder supplies. A host that has durably saved a
// summary may replace the covered part of Input with its projection.
type Recovery struct {
	After    sessionstore.Sequence
	Turn     session.Turn
	Pending  int
	Effort   llm.ReasoningEffort
	Input    []llm.Item
	Calls    []OpenCall
	Required map[string]string // tool name to a call that needs its translator
}

// OpenCall retains the translation, so recovery waits for the recorded
// operations without translating or submitting the call again.
type OpenCall struct {
	TurnID     session.TurnID
	Call       llm.ToolCall
	Status     tool.CallStatus
	Operations []operation.Operation
}

// Reconstruct replays a durable prefix ending at a request boundary into a
// fresh builder. It only renders recorded results. It cannot run a tool,
// enqueue an operation, contact a model or mutate a session.
func Reconstruct(ctx context.Context, items []sessionstore.Item, builder contextbuilder.Builder, tools tool.Registry) (*Recovery, error) {
	if len(items) == 0 || items[len(items)-1].Kind != sessionstore.ItemTurn {
		return nil, errors.New("recovery requires a committed turn")
	}
	current := &coordinator{dependencies: Dependencies{ContextBuilder: builder, Tools: tools}, state: newLoopState()}
	seed := &Recovery{Required: make(map[string]string)}
	for _, item := range items {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		if item.Kind == sessionstore.ItemFork {
			return nil, errors.New("cannot checkpoint inherited turns")
		}
		if status, ok := item.Data.(sessionstore.ToolCallStatus); ok && toolCallRequiresTranslator(status) {
			if call, ok := current.state.toolCalls[toolCallKey{turnID: status.TurnID, callID: status.CallID}]; ok {
				seed.Required[call.toolCall.Name] = status.CallID
			}
		}
		if err := current.restoreItem(item); err != nil {
			return nil, fmt.Errorf("reconstruct item %d: %w", item.Sequence, err)
		}
		if in, ok := item.Data.(inbox.Input); ok && in.Kind == inbox.InputControl {
			msg, err := in.DecodeControlMessage()
			if err != nil {
				return nil, err
			}
			if settings, ok := msg.Parameters.(inbox.Settings); ok {
				seed.Effort = settings.ReasoningEffort
			}
		}
	}
	last := items[len(items)-1]
	seed.Turn = last.Data.(session.Turn)
	seed.After = last.Sequence
	seed.Pending = current.pendingInputs()
	built, err := builder.Build()
	if err != nil {
		return nil, fmt.Errorf("reconstruct request: %w", err)
	}
	if len(built.Request.Input) == 0 {
		return nil, errors.New("reconstructed request has no system prompt")
	}
	seed.Input = built.Request.Input[1:]
	for key, call := range current.state.toolCalls {
		if call.status == nil {
			return nil, fmt.Errorf("call %q has no durable translation", key.callID)
		}
		open := OpenCall{TurnID: key.turnID, Call: call.toolCall, Status: *call.status}
		for _, id := range call.status.WaitingFor {
			op, ok := current.state.operations[id]
			if !ok {
				return nil, fmt.Errorf("call %q missing operation %q", key.callID, id)
			}
			open.Operations = append(open.Operations, op)
		}
		seed.Calls = append(seed.Calls, open)
	}
	return seed, nil
}

// resumeToolCalls runs once, after both the prefix and tail have been
// restored. A recorded status already owns its call, including any
// outstanding operations. Only calls missing their first status are
// ambiguous. Record their errors in stable order so even a second crash
// partway through this batch yields the same model input.
func (current *coordinator) resumeToolCalls(ctx context.Context) ([]sessionstore.ToolCallStatus, error) {
	message := current.dependencies.UnrecordedCallError
	if message == "" {
		return current.scheduleToolCalls(ctx)
	}
	var interrupted []sessionstore.ToolCallStatus
	for key, call := range current.state.toolCalls {
		if call.status == nil {
			interrupted = append(interrupted, sessionstore.ToolCallStatus{
				TurnID: key.turnID, CallID: key.callID, Status: tool.ErrorStatus(message, 0),
			})
		}
	}
	slices.SortFunc(interrupted, func(a, b sessionstore.ToolCallStatus) int {
		return cmp.Or(cmp.Compare(a.TurnID, b.TurnID), cmp.Compare(a.CallID, b.CallID))
	})
	for _, status := range interrupted {
		if err := current.recordToolCallStatus(ctx, status); err != nil {
			return nil, err
		}
	}
	return interrupted, nil
}

func (current *coordinator) recoverPrefix(seed *Recovery) error {
	if seed.After == sessionstore.BeforeFirst || seed.Turn.ID == "" || seed.Pending < 0 {
		return errors.New("invalid recovery boundary")
	}
	for name, id := range seed.Required {
		if _, ok := current.dependencies.Tools.Resolve(name); !ok {
			return fmt.Errorf("tool %q required by recorded call %q is not available", name, id)
		}
	}
	state := &current.state
	state.currentTurnID, state.currentTurnType = seed.Turn.ID, seed.Turn.Type
	state.availableInputs, state.currentTurnInputs = seed.Pending, seed.Pending
	for _, open := range seed.Calls {
		if open.Call.CallID == "" || open.TurnID == "" || len(open.Status.WaitingFor) == 0 || len(open.Status.WaitingFor) != len(open.Operations) {
			return errors.New("invalid open call in recovery")
		}
		key := toolCallKey{turnID: open.TurnID, callID: open.Call.CallID}
		call := toolCallState{toolCall: open.Call, status: &open.Status, operations: map[operation.ID]struct{}{}}
		for i, op := range open.Operations {
			if op.ID != open.Status.WaitingFor[i] {
				return fmt.Errorf("wrong operation %q for recovered call %q", op.ID, key.callID)
			}
			call.operations[op.ID] = struct{}{}
			current.addOperationToLocalState(op)
		}
		state.toolCalls[key] = call
	}
	builder := current.dependencies.ContextBuilder
	if seed.Effort != "" {
		builder.AddControlMessage(inbox.ControlMessage{Mode: inbox.UpdateSettings, Parameters: inbox.Settings{ReasoningEffort: seed.Effort}})
	}
	builder.AddModelResponse(llm.Response{Output: seed.Input})
	return nil
}
