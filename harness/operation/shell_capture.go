package operation

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// A default shell capture is up to 40,000 runes. Use bounded scratch
// for typical multiline output, leaving tiny and oversized states on
// the ordinary decoder.
const (
	minShellCapture  = 4 << 10
	shellScratchSize = 64 << 10
)

// As in DecodeShellExit, shadow only the fields we handle differently.
// The rest of the state, including size and exit fields, decodes as usual.
func decodeShellCapture(current Operation) (ShellState, error) {
	var state struct {
		ShellState
		Result *struct {
			ShellResult
			Out, Err capturedText
		}
	}
	if err := decodeShellState(current, &state); err != nil {
		return ShellState{}, err
	}
	if r := state.Result; r != nil {
		r.ShellResult.Out, r.ShellResult.Err = string(r.Out), string(r.Err)
		r.Out, r.Err = "", ""
		state.ShellState.Result = &r.ShellResult
	}
	return state.ShellState, nil
}

type capturedText string

func (dst *capturedText) UnmarshalJSON(raw []byte) error {
	if len(raw) < minShellCapture || raw[0] != '"' {
		return json.Unmarshal(raw, (*string)(dst))
	}
	// The strict decoder has validated this string. Copy plain text
	// directly so the result never borrows the operation's saved bytes.
	if bytes.IndexByte(raw, '\\') < 0 {
		*dst = capturedText(raw[1 : len(raw)-1])
		return nil
	}
	return dst.unquote(raw)
}

// Keep the stack buffer off the common path. Only the string escapes.
func (dst *capturedText) unquote(raw []byte) error {
	var scratch [shellScratchSize]byte
	text, err := jsontext.AppendUnquote(scratch[:0], raw)
	if err == nil {
		*dst = capturedText(text)
	}
	return err
}
