package coordinator

import (
	"encoding/json/jsontext"
	"testing"
)

func TestWithoutItemAttribution(t *testing.T) {
	for _, raw := range []string{
		``, `null`, `{}`, `{"input_tokens":7, "cost":0.0042}`,
		`{"items":{"attribution":{}},"other":{"items":12}}`,
		`{"attribution":{"items":null}}`, `{"attribution":{"items":17}}`,
		`{"attribution":{"items":[]}}`, `{"attribution":{},"items":{}}`,
		`{"attribution":{"items":{}}`,
	} {
		if got := withoutItemAttribution(jsontext.Value(raw)); string(got) != raw {
			t.Errorf("usage %q became %q", raw, got)
		}
	}
	for _, raw := range []string{
		`{"attribution":{"items":{}}}`,
		`{"\u0061ttribution":{"it\u0065ms":{"msg_1":{}}}}`,
	} {
		if got := withoutItemAttribution(jsontext.Value(raw)); string(got) != `{"attribution":{}}` {
			t.Errorf("usage %q became %q", raw, got)
		}
	}
}
