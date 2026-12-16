package localfile

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

// LogEncoder writes the same JSONL records as Store. Use it with a staging
// file or a buffer. An error may leave a partial record, so callers must
// discard that output. The caller owns validation, flushing and publication.
type LogEncoder struct {
	out *jsontext.Encoder
}

func NewLogEncoder(w io.Writer) *LogEncoder {
	return &LogEncoder{out: jsontext.NewEncoder(w)}
}

// envelope keeps the payload typed all the way to the encoder. A raw JSON
// intermediary would copy and validate every model response a second time.
type envelope struct {
	Type recordType `json:"type"`
	Data any        `json:"data"`
}

// WriteItem moves a tool status's operation snapshots beside the item,
// without changing the in-memory status.
func (enc *LogEncoder) WriteItem(item sessionstore.Item) error {
	record := itemRecord{Item: item}
	if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
		record.Operations, status.Operations = status.Operations, nil
		record.Item.Data = status
	}
	return enc.write(recordItem, record)
}

// WriteOperation records a change to an operation initialized by an item.
func (enc *LogEncoder) WriteOperation(value operation.Operation) error {
	return enc.write(recordOperation, operationRecord{Operation: value})
}

func (enc *LogEncoder) write(kind recordType, data any) error {
	return json.MarshalEncode(enc.out, envelope{Type: kind, Data: data})
}

func (enc *LogEncoder) initial(value session.Session, items []sessionstore.Item) error {
	if err := validateSessionID(value.ID); err != nil {
		return err
	}
	if err := enc.write(recordSession, sessionRecord{Version: formatVersion, Session: value}); err != nil {
		return fmt.Errorf("encode session: %w", err)
	}

	for index, item := range items {
		if item.Sequence != sessionstore.Sequence(index+1) {
			return fmt.Errorf("item %d has non-contiguous sequence %d", index, item.Sequence)
		}
		if item.RecordedAt.IsZero() {
			return fmt.Errorf("item %d recorded time is zero", index)
		}
		if err := enc.WriteItem(item); err != nil {
			return fmt.Errorf("encode item %d: %w", index, err)
		}
	}
	return nil
}
