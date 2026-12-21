package coordinator

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// Codex reports every item still in context on every turn. Saving those
// maps in the session and its event stream makes both logs grow quadratically.
// Keep request_fields (including tool tokens) and other provider extensions.
func withoutItemAttribution(raw jsontext.Value) jsontext.Value {
	if !bytes.Contains(raw, []byte(`"items"`)) && !bytes.Contains(raw, []byte(`\u`)) {
		return raw
	}
	var usage struct {
		Attribution struct {
			Items *struct{}      `json:"items,omitzero"`
			Other jsontext.Value `json:",embed"`
		} `json:"attribution"`
		Other jsontext.Value `json:",embed"`
	}
	if err := json.Unmarshal(raw, &usage); err != nil || usage.Attribution.Items == nil {
		return raw
	}
	usage.Attribution.Items = nil
	trimmed, err := json.Marshal(usage)
	if err != nil {
		return raw
	}
	return trimmed
}
