package localfile

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"math"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

const formatVersion = 2

type recordType string

const (
	recordSession   recordType = "session"
	recordItem      recordType = "item"
	recordOperation recordType = "operation"
)

type logRecord struct {
	Type recordType     `json:"type"`
	Data jsontext.Value `json:"data"`
}

type sessionRecord struct {
	Version int
	Session session.Session
}

type itemRecord struct {
	Item       sessionstore.Item
	Operations []operation.Operation `json:",omitempty"`
}

type operationRecord struct {
	Operation operation.Operation
}

// recordLine is a record line decoded in one pass: Data has the fields of
// every record type, and Type says which of them the record holds. A
// logRecord copies its data to decode it a second time, which on a large
// session took more than a third of the decode. Data is nil for a line
// without data, whose record decodes its missing data as before.
type recordLine struct {
	Type recordType    `json:"type"`
	Data *recordFields `json:"data"`
}

type recordFields struct {
	sessionRecord
	itemRecord
	operationRecord
}

// historyLine shadows only the standalone Operation field. History readers
// still validate updates, but need no copy of their recovery payloads.
// The Operations snapshots on tool-call items remain part of the history.
type historyLine struct {
	Type recordType `json:"type"`
	Data *struct {
		recordFields
		Update *struct {
			operation.Operation
			State, Idempotency skippedValue
		} `json:"Operation"`
	} `json:"data"`
}

type skippedValue struct{}

func (*skippedValue) UnmarshalJSONFrom(in *jsontext.Decoder) error {
	_, err := in.ReadValue()
	return err
}

func (history *historyLine) decode(line []byte, out *recordLine) bool {
	*history = historyLine{}
	if json.Unmarshal(line, history) != nil || history.Data == nil {
		return false
	}
	out.Type, out.Data = history.Type, &history.Data.recordFields
	if history.Data.Update != nil {
		out.Data.Operation = history.Data.Update.Operation
	}
	return true
}

type replayMode uint8

const (
	restoreOperations replayMode = iota
	historyOnly
)

// recordData is a record's data: from its line's one-pass decode when that
// succeeded, else decoded by the record type's own fields. Only the one-pass
// decode fails on a field of another record type with a value wrong for it.
func recordData[T any](decoded bool, value T, data jsontext.Value) (T, error) {
	if decoded {
		return value, nil
	}
	var own T
	err := json.Unmarshal(data, &own)
	return own, err
}

func decodeLog(encoded []byte) (storedState, int64, error) {
	return decodeRecords(bytes.NewReader(encoded), storedState{}, nil, restoreOperations)
}

// committedLine yields only complete records. A final unterminated
// fragment is ignored by ordinary replay and invalidates a checkpoint
// whose expected size extends into it.
func committedLine(data []byte, atEOF bool) (int, []byte, error) {
	if end := bytes.IndexByte(data, '\n'); end >= 0 {
		return end + 1, data[:end], nil
	}
	if atEOF {
		return len(data), nil, nil
	}
	return 0, nil, nil
}

// decodeRecords decodes a complete log or its tail after a validated
// checkpoint. The same sequence and state-machine checks apply to both.
// A fork changes ownership of the prefix and requires a complete replay.
func decodeRecords(
	reader io.Reader,
	value storedState,
	offsets *[]int64,
	mode replayMode,
) (storedState, int64, error) {
	tail := value.Snapshot.Session.ID != ""
	scanner := bufio.NewScanner(reader)
	scanner.Split(committedLine)
	scanner.Buffer(make([]byte, 0, 64<<10), math.MaxInt)
	// Stream the bytes while retaining decoded records only. A later
	// fork marker can still change ownership of earlier items.
	var records []recordLine
	itemCount := int(value.itemSequence)
	inheritedItemCount := 0
	var offset int64
	// Unmarshal needs an address. Reuse the envelope, clearing it each
	// time so earlier records keep their own data and missing fields stay zero.
	var one recordLine
	var history historyLine
	for lineIndex := 0; scanner.Scan(); lineIndex++ {
		line := scanner.Bytes()
		start := offset
		offset += int64(len(line)) + 1
		one = recordLine{}
		var decoded bool
		if mode == historyOnly {
			decoded = history.decode(line, &one)
		} else {
			decoded = json.Unmarshal(line, &one) == nil && one.Data != nil
		}
		var data jsontext.Value
		if !decoded {
			var record logRecord
			if err := json.Unmarshal(line, &record); err != nil {
				return storedState{}, 0, fmt.Errorf("decode record %d: %w", lineIndex+1, err)
			}
			one = recordLine{Type: record.Type, Data: new(recordFields)}
			data = record.Data
		}
		switch one.Type {
		case recordSession:
			if tail || lineIndex != 0 {
				return storedState{}, 0, fmt.Errorf("session record must be first")
			}
			header, err := recordData(decoded, one.Data.sessionRecord, data)
			if err != nil {
				return storedState{}, 0, fmt.Errorf("decode session record: %w", err)
			}
			if header.Version == 1 {
				return storedState{}, 0, fmt.Errorf(
					"legacy session format version 1 cannot be resumed",
				)
			}
			if header.Version != formatVersion {
				return storedState{}, 0, fmt.Errorf("unsupported session format version %d", header.Version)
			}
			if err := validateSessionID(header.Session.ID); err != nil {
				return storedState{}, 0, err
			}
			if header.Session.CreatedAt.IsZero() {
				return storedState{}, 0, fmt.Errorf("session %q creation time is zero", header.Session.ID)
			}
			value = newStoredState(header.Session.ID, header.Session.CreatedAt)
		case recordItem:
			if !tail && lineIndex == 0 {
				return storedState{}, 0, fmt.Errorf("session record must be first")
			}
			itemValue, err := recordData(decoded, one.Data.itemRecord, data)
			if err != nil {
				return storedState{}, 0, fmt.Errorf("decode item record: %w", err)
			}
			wantSequence := sessionstore.Sequence(itemCount + 1)
			if itemValue.Item.Sequence != wantSequence {
				return storedState{}, 0, fmt.Errorf(
					"item %d has sequence %d, want %d",
					itemCount,
					itemValue.Item.Sequence,
					wantSequence,
				)
			}
			if itemValue.Item.RecordedAt.IsZero() {
				return storedState{}, 0, fmt.Errorf("item %d recorded time is zero", itemCount)
			}
			if itemValue.Item.Kind != sessionstore.ItemToolCallStatus && len(itemValue.Operations) != 0 {
				return storedState{}, 0, fmt.Errorf(
					"item %d of kind %q initializes operations",
					itemCount,
					itemValue.Item.Kind,
				)
			}
			itemCount++
			if offsets != nil {
				*offsets = append(*offsets, start)
			}
			if itemValue.Item.Kind == sessionstore.ItemFork {
				if tail {
					return storedState{}, 0, fmt.Errorf("cannot resume across a fork")
				}
				inheritedItemCount = itemCount
			}
			one.Data.itemRecord = itemValue
			records = append(records, one)
		case recordOperation:
			if !tail && lineIndex == 0 {
				return storedState{}, 0, fmt.Errorf("session record must be first")
			}
			update, err := recordData(decoded, one.Data.operationRecord, data)
			if err != nil {
				return storedState{}, 0, fmt.Errorf("decode operation record: %w", err)
			}
			one.Data.operationRecord = update
			records = append(records, one)
		default:
			return storedState{}, 0, fmt.Errorf("unsupported record type %q", one.Type)
		}
	}

	if err := scanner.Err(); err != nil {
		return storedState{}, 0, fmt.Errorf("read session records: %w", err)
	}
	if offset == 0 && !tail {
		return storedState{}, 0, fmt.Errorf("session log has no committed records")
	}
	if count := itemCount - int(value.itemSequence); count > 0 {
		value.Items = make([]sessionstore.Item, 0, count)
	}

	replayedItems := 0
	for recordIndex, record := range records {
		switch record.Type {
		case recordItem:
			itemIndex := replayedItems
			replayedItems++
			if itemIndex < inheritedItemCount {
				if len(record.Data.Operations) != 0 {
					return storedState{}, 0, fmt.Errorf("inherited item %d initializes operations", itemIndex)
				}
				value.inheritItem(record.Data.Item)
				continue
			}
			if err := replayItem(&value, record.Data.itemRecord); err != nil {
				return storedState{}, 0, fmt.Errorf("apply item %d: %w", itemIndex, err)
			}
		case recordOperation:
			if replayedItems < inheritedItemCount {
				return storedState{}, 0, fmt.Errorf(
					"operation record %d appears in inherited history",
					recordIndex+2,
				)
			}
			if err := value.saveOperation(record.Data.Operation); err != nil {
				return storedState{}, 0, fmt.Errorf("apply operation record: %w", err)
			}
		}
	}
	return value, offset, nil
}

func replayItem(state *storedState, record itemRecord) error {
	switch record.Item.Kind {
	case sessionstore.ItemInput:
		return state.appendInput(record.Item.Data.(inbox.Input), record.Item.RecordedAt)
	case sessionstore.ItemTurn:
		return state.appendTurn(record.Item.Data.(session.Turn), record.Item.RecordedAt)
	case sessionstore.ItemModelResponse:
		return state.appendModelResponse(
			record.Item.Data.(sessionstore.ModelResponse),
			record.Item.RecordedAt,
		)
	case sessionstore.ItemToolCallStatus:
		return state.appendToolCallStatus(
			record.Item.Data.(sessionstore.ToolCallStatus),
			record.Operations,
			record.Item.RecordedAt,
		)
	default:
		return fmt.Errorf("unexpected owned item kind %q", record.Item.Kind)
	}
}

func encodeRecord(kind recordType, value any) ([]byte, error) {
	encoded, err := json.Marshal(envelope{Type: kind, Data: value})
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(encoded, '\n') >= 0 {
		return nil, fmt.Errorf("encoded record contains a newline")
	}
	return append(encoded, '\n'), nil
}
