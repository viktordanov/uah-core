package operation

import (
	"encoding/json/jsontext"
	"errors"
)

// DecodeShellExit reads the executed command and an explicit exit status
// without allocating the captured output. A missing or null ExitCode is
// insufficient evidence of success even though an int would decode as zero.
func DecodeShellExit(current Operation) (ShellInput, int, error) {
	// Shadow only the fields whose decoding differs. Keep the same checks
	// on every other field as DecodeShellState, including input and sizes.
	var state struct {
		ShellState
		Result *struct {
			ShellResult
			Out, Err discardedText
			ExitCode *int
		}
	}
	if err := decodeShellState(current, &state); err != nil {
		return ShellInput{}, 0, err
	}
	if current.Status != StatusCompleted || state.TerminalError != "" || state.Result == nil || state.Result.ExitCode == nil {
		return ShellInput{}, 0, errors.New("shell operation has no recorded exit")
	}
	return state.Input, *state.Result.ExitCode, nil
}

type discardedText struct{}

func (*discardedText) UnmarshalJSONFrom(in *jsontext.Decoder) error {
	switch in.PeekKind() {
	case '"', 'n':
		return in.SkipValue()
	default:
		return errors.New("expected a string or null")
	}
}
