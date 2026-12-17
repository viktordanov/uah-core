package operation_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/viktordanov/uah-core/harness/operation"
)

func TestDecodeShellCaptureMatchesDefault(t *testing.T) {
	lines := strings.Repeat("one\n\t\"two\" \\ 三 🚲\x00", 600)
	plain := strings.Repeat("水", 2800)
	for name, result := range map[string]*operation.ShellResult{
		"missing":   nil,
		"empty":     {},
		"mixed":     {Out: lines, Err: plain, OutSize: 100000, ErrSize: 9000, ExitCode: 23},
		"escaped":   {Out: lines, Err: lines},
		"oversized": {Out: strings.Repeat(lines, 8)},
	} {
		t.Run(name, func(t *testing.T) {
			input := operation.ShellState{
				Input:     operation.ShellInput{Command: strings.Repeat("a", 4096), Shell: "/bin/sh"},
				InlineOut: []byte("other fields"), Result: result, ErrTruncated: true,
			}
			op := shellOperationWithState(t, "output", input)
			var want operation.ShellState
			if err := json.Unmarshal(op.State, &want); err != nil {
				t.Fatal(err)
			}
			got, err := operation.DecodeShellState(op)
			if err != nil {
				t.Fatal(err)
			}
			clear(op.State)
			if !reflect.DeepEqual(got, want) {
				t.Fatal("decoded state differs or borrows saved bytes")
			}
		})
	}

	// Exercise JSON that the shell encoder itself would never produce.
	for _, field := range []string{
		`"Out":null,"Err":"ok"`, `"Out":17`, `"Err":{}`, `"Out":"a","Out":"b"`, `"Out":"\uD800"`,
		`"Out":"` + strings.Repeat(`\uD83D\uDEB2`, 400) + `"`, `"Err":"` + string([]byte{0xff}) + `"`,
	} {
		raw := jsontext.Value(`{"BaseDirectory":"` + plain + `","Result":{` + field + `}}`)
		var want operation.ShellState
		wantErr := json.Unmarshal(raw, &want)
		op := operation.Operation{
			Type: operation.TypeShell, Version: operation.VersionShell,
			MaxOutputLength: operation.DefaultMaxOutputLength, State: raw,
		}
		got, err := operation.DecodeShellState(op)
		if (err == nil) != (wantErr == nil) || err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("field %.30q: decode error %v, standard error %v", field, err, wantErr)
		}
	}
}

func BenchmarkDecodeShellCapture(b *testing.B) {
	state := operation.ShellState{Result: &operation.ShellResult{Out: strings.Repeat("123456789 abcdefghi\n", 2000)}}
	data, err := json.Marshal(state)
	if err != nil {
		b.Fatal(err)
	}
	op := operation.Operation{
		Type: operation.TypeShell, Version: operation.VersionShell,
		MaxOutputLength: operation.DefaultMaxOutputLength, State: data,
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := operation.DecodeShellState(op); err != nil {
			b.Fatal(err)
		}
	}
}
