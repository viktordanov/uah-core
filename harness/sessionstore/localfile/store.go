// Package localfile persists session history and operation state in local files.
package localfile

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

const sessionFileSuffix = ".session.jsonl"

type cachedWriteState struct {
	head sessionHead
	file os.FileInfo
}

// resumedSession is what Resume decoded, with the file it decoded it from.
// While the file is unchanged, the items serve the history pages of the run
// that resumed the session until a page reaches the end, and the head serves
// its first write.
type resumedSession struct {
	id            session.ID
	file          os.FileInfo
	items         []sessionstore.Item
	head          sessionHead
	committedSize int64
}

type Store struct {
	directory            string
	writeStateCacheMutex sync.Mutex
	writeStateCache      map[session.ID]cachedWriteState
	resumedMutex         sync.Mutex
	resumed              *resumedSession
	observers            map[sessionstore.ObserverID]sessionstore.Observer
	observerOrder        []sessionstore.ObserverID
}

var _ sessionstore.Store = (*Store)(nil)

func New(directory string) (*Store, error) {
	if strings.TrimSpace(directory) == "" {
		return nil, fmt.Errorf("session store directory is empty")
	}
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("resolve session store directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o700); err != nil {
		return nil, fmt.Errorf("create session store directory: %w", err)
	}
	return &Store{
		directory:       absolute,
		writeStateCache: make(map[session.ID]cachedWriteState),
		observers:       make(map[sessionstore.ObserverID]sessionstore.Observer),
	}, nil
}

func (store *Store) AddObserver(observer sessionstore.Observer) sessionstore.ObserverID {
	if observer == nil {
		return uuid.Nil()
	}
	id := uuid.New()
	store.observers[id] = observer
	store.observerOrder = append(store.observerOrder, id)
	return id
}

func (store *Store) RemoveObserver(id sessionstore.ObserverID) {
	delete(store.observers, id)
}

func (store *Store) Create(ctx context.Context, id session.ID) (sessionstore.Snapshot, error) {
	if err := validateSessionID(id); err != nil {
		return sessionstore.Snapshot{}, err
	}
	if err := context.Cause(ctx); err != nil {
		return sessionstore.Snapshot{}, err
	}

	state := newStoredState(id, time.Now().UTC())
	if err := store.publishInitialState(state); err != nil {
		return sessionstore.Snapshot{}, fmt.Errorf("create session %q: %w", id, err)
	}
	return state.Snapshot, nil
}

func (store *Store) Inspect(ctx context.Context, id session.ID) (sessionstore.Snapshot, error) {
	state, _, err := store.readState(ctx, id, historyOnly)
	if err != nil {
		return sessionstore.Snapshot{}, err
	}
	return state.Snapshot, nil
}

func (store *Store) Items(
	ctx context.Context,
	id session.ID,
	after sessionstore.Sequence,
	limit int,
) (sessionstore.Page, error) {
	if limit <= 0 {
		return sessionstore.Page{}, fmt.Errorf("item page limit must be positive")
	}

	if err := validateSessionID(id); err != nil {
		return sessionstore.Page{}, err
	}
	if err := context.Cause(ctx); err != nil {
		return sessionstore.Page{}, err
	}
	history, resumed := store.resumedItems(id)
	if !resumed {
		state, _, err := store.readState(ctx, id, historyOnly)
		if err != nil {
			return sessionstore.Page{}, err
		}
		history = state.Items
	}
	start := min(uint64(after), uint64(len(history)))
	end := min(start+uint64(limit), uint64(len(history)))
	items := append([]sessionstore.Item(nil), history[start:end]...)
	nextAfter := after
	if len(items) > 0 {
		nextAfter = items[len(items)-1].Sequence
	}
	if resumed && end == uint64(len(history)) {
		// The restore has the history now; a later read is not part of it.
		store.releaseResumedItems(id)
	}
	return sessionstore.Page{
		Items:     items,
		NextAfter: nextAfter,
		More:      end < uint64(len(history)),
	}, nil
}

func (store *Store) AppendInput(ctx context.Context, id session.ID, input inbox.Input) error {
	head, committedSize, err := store.loadWriteState(ctx, id)
	if err != nil {
		return err
	}
	item, err := head.appendInput(input, time.Now().UTC())
	if err != nil {
		return err
	}
	if err := store.append(id, head, committedSize, recordItem, itemRecord{
		Item: item,
	}); err != nil {
		return err
	}
	store.notifyObservers(id, item)
	return nil
}

func (store *Store) AppendTurn(ctx context.Context, id session.ID, turn session.Turn) error {
	head, committedSize, err := store.loadWriteState(ctx, id)
	if err != nil {
		return err
	}
	item, err := head.appendTurn(turn, time.Now().UTC())
	if err != nil {
		return err
	}
	if err := store.append(id, head, committedSize, recordItem, itemRecord{
		Item: item,
	}); err != nil {
		return err
	}
	store.notifyObservers(id, item)
	return nil
}

func (store *Store) AppendModelResponse(
	ctx context.Context,
	id session.ID,
	response sessionstore.ModelResponse,
) error {
	head, committedSize, err := store.loadWriteState(ctx, id)
	if err != nil {
		return err
	}
	item, err := head.appendModelResponse(response, time.Now().UTC())
	if err != nil {
		return err
	}
	if err := store.append(id, head, committedSize, recordItem, itemRecord{
		Item: item,
	}); err != nil {
		return err
	}
	store.notifyObservers(id, item)
	return nil
}

func (store *Store) AppendToolCallStatus(
	ctx context.Context,
	id session.ID,
	status sessionstore.ToolCallStatus,
) error {
	head, committedSize, err := store.loadWriteState(ctx, id)
	if err != nil {
		return err
	}
	operations := status.Operations
	status.Operations = nil
	item, err := head.appendToolCallStatus(status, operations, time.Now().UTC())
	if err != nil {
		return err
	}
	if err := store.append(id, head, committedSize, recordItem, itemRecord{
		Item:       item,
		Operations: operations,
	}); err != nil {
		return err
	}
	status.Operations = operations
	item.Data = status
	store.notifyObservers(id, item)
	return nil
}

func (store *Store) SaveOperation(
	ctx context.Context,
	id session.ID,
	value operation.Operation,
) error {
	if err := validateOperation(value); err != nil {
		return err
	}
	head, committedSize, err := store.loadWriteState(ctx, id)
	if err != nil {
		return err
	}
	if _, err := head.checkUpdate(value); err != nil {
		return err
	}
	return store.append(
		id,
		head,
		committedSize,
		recordOperation,
		operationRecord{Operation: value},
	)
}

func (store *Store) Resume(ctx context.Context, id session.ID) (sessionstore.ResumeState, error) {
	// A previous run's append position must not win over the log we
	// are about to read, even if the new read fails.
	store.evictCachedWriteState(id)
	store.evictResumedState(id)
	// Stat before reading, so that a write in between shows as a change.
	file, statErr := os.Lstat(store.sessionPath(id))
	state, committedSize, err := store.readState(ctx, id, restoreOperations)
	if err != nil {
		return sessionstore.ResumeState{}, err
	}
	if statErr == nil {
		store.resumedMutex.Lock()
		store.resumed = &resumedSession{
			id:            id,
			file:          file,
			items:         state.Items,
			head:          state.sessionHead,
			committedSize: committedSize,
		}
		store.resumedMutex.Unlock()
	}
	return state.resume(), nil
}

func (store *Store) Fork(
	ctx context.Context,
	id session.ID,
	parentID session.ID,
	previousTurnID session.TurnID,
) (sessionstore.Snapshot, error) {
	if err := validateSessionID(id); err != nil {
		return sessionstore.Snapshot{}, err
	}
	if id == parentID {
		return sessionstore.Snapshot{}, fmt.Errorf("fork session %q onto itself", id)
	}
	parent, _, err := store.readState(ctx, parentID, historyOnly)
	if err != nil {
		return sessionstore.Snapshot{}, fmt.Errorf("fork parent %q: %w", parentID, err)
	}
	state, err := forkStoredState(parent, id, previousTurnID, time.Now().UTC())
	if err != nil {
		return sessionstore.Snapshot{}, err
	}
	if err := store.publishInitialState(state); err != nil {
		return sessionstore.Snapshot{}, fmt.Errorf("fork session %q: %w", id, err)
	}
	store.notifyObservers(id, state.Items[len(state.Items)-1])
	return state.Snapshot, nil
}

func (store *Store) notifyObservers(id session.ID, item sessionstore.Item) {
	for _, observerID := range store.observerOrder {
		if observer, exists := store.observers[observerID]; exists {
			observer(id, item)
		}
	}
}

func (store *Store) readState(
	ctx context.Context,
	id session.ID,
	mode replayMode,
) (storedState, int64, error) {
	if err := validateSessionID(id); err != nil {
		return storedState{}, 0, err
	}
	if err := context.Cause(ctx); err != nil {
		return storedState{}, 0, err
	}
	file, _, err := openRegular(store.sessionPath(id), os.O_RDONLY)
	if err != nil {
		return storedState{}, 0, fmt.Errorf("read session %q: %w", id, err)
	}
	defer closeReader(file)
	state, committedSize, err := decodeRecords(file, storedState{}, nil, mode)
	if err != nil {
		return storedState{}, 0, fmt.Errorf("read session %q: %w", id, err)
	}
	if state.Snapshot.Session.ID != id {
		return storedState{}, 0, fmt.Errorf(
			"read session %q: file contains session %q",
			id,
			state.Snapshot.Session.ID,
		)
	}
	return state, committedSize, nil
}

// resumedItems returns the history Resume decoded, while the file is
// unchanged and no page has reached its end.
func (store *Store) resumedItems(id session.ID) ([]sessionstore.Item, bool) {
	store.resumedMutex.Lock()
	resumed := store.resumed
	store.resumedMutex.Unlock()
	if resumed == nil || resumed.id != id || resumed.items == nil || !store.unchanged(resumed) {
		return nil, false
	}
	return resumed.items, true
}

// takeResumedHead returns the head Resume decoded for a write, while the file
// is unchanged. The write changes the head and the file, so it takes them.
func (store *Store) takeResumedHead(id session.ID) (sessionHead, int64, bool) {
	store.resumedMutex.Lock()
	resumed := store.resumed
	if resumed != nil && resumed.id == id {
		store.resumed = nil
	}
	store.resumedMutex.Unlock()
	if resumed == nil || resumed.id != id || !store.unchanged(resumed) {
		return sessionHead{}, 0, false
	}
	return resumed.head, resumed.committedSize, true
}

func (store *Store) releaseResumedItems(id session.ID) {
	store.resumedMutex.Lock()
	if store.resumed != nil && store.resumed.id == id {
		released := *store.resumed
		released.items = nil
		store.resumed = &released
	}
	store.resumedMutex.Unlock()
}

// unchanged reports whether the session file is the one Resume decoded, and
// forgets what Resume decoded when it is not.
func (store *Store) unchanged(resumed *resumedSession) bool {
	file, err := os.Lstat(store.sessionPath(resumed.id))
	if err == nil && sameLog(file, resumed.file) {
		return true
	}
	store.evictResumedState(resumed.id)
	return false
}

func (store *Store) evictResumedState(id session.ID) {
	store.resumedMutex.Lock()
	if store.resumed != nil && store.resumed.id == id {
		store.resumed = nil
	}
	store.resumedMutex.Unlock()
}

func (store *Store) loadWriteState(
	ctx context.Context,
	id session.ID,
) (sessionHead, int64, error) {
	if err := validateSessionID(id); err != nil {
		return sessionHead{}, 0, err
	}
	if err := context.Cause(ctx); err != nil {
		return sessionHead{}, 0, err
	}
	if head, committedSize, ok := store.getCachedWriteState(id); ok {
		store.evictResumedState(id)
		return head, committedSize, nil
	}
	if head, committedSize, ok := store.takeResumedHead(id); ok {
		return head, committedSize, nil
	}
	state, committedSize, err := store.readState(ctx, id, historyOnly)
	if err != nil {
		return sessionHead{}, 0, err
	}
	return state.sessionHead, committedSize, nil
}

func (store *Store) publishInitialState(state storedState) error {
	id := state.Snapshot.Session.ID
	store.evictResumedState(id)
	var size int64
	err := publishWith(store.directory, store.sessionPath(id), func(file io.Writer) error {
		// A new session writes a single small header. Only forks need buffering.
		var out *bufio.Writer
		if len(state.Items) != 0 {
			out = bufio.NewWriterSize(file, 64<<10)
			file = out
		}
		enc := NewLogEncoder(file)
		if err := enc.initial(state.Snapshot.Session, state.Items); err != nil {
			return err
		}
		size = enc.out.OutputOffset()
		if out != nil {
			return out.Flush()
		}
		return nil
	})
	if err != nil {
		store.evictCachedWriteState(id)
		return err
	}
	store.putCachedWriteState(id, state.sessionHead, size)
	return nil
}

func (store *Store) append(
	id session.ID,
	head sessionHead,
	committedSize int64,
	kind recordType,
	value any,
) error {
	encoded, err := encodeRecord(kind, value)
	if err != nil {
		store.evictCachedWriteState(id)
		return err
	}
	if err := appendFile(store.sessionPath(id), committedSize, encoded); err != nil {
		store.evictCachedWriteState(id)
		return err
	}
	store.putCachedWriteState(id, head, committedSize+int64(len(encoded)))
	return nil
}

func (store *Store) getCachedWriteState(id session.ID) (sessionHead, int64, bool) {
	store.writeStateCacheMutex.Lock()
	cached, ok := store.writeStateCache[id]
	store.writeStateCacheMutex.Unlock()
	if !ok {
		return sessionHead{}, 0, false
	}
	file, err := os.Lstat(store.sessionPath(id))
	if err != nil || !sameLog(file, cached.file) {
		store.evictCachedWriteState(id)
		return sessionHead{}, 0, false
	}
	return cached.head, cached.file.Size(), true
}

func (store *Store) putCachedWriteState(id session.ID, head sessionHead, committedSize int64) {
	file, err := os.Lstat(store.sessionPath(id))
	if err != nil || !file.Mode().IsRegular() || file.Size() != committedSize {
		store.evictCachedWriteState(id)
		return
	}
	store.writeStateCacheMutex.Lock()
	store.writeStateCache[id] = cachedWriteState{head: head, file: file}
	store.writeStateCacheMutex.Unlock()
}

func (store *Store) evictCachedWriteState(id session.ID) {
	store.writeStateCacheMutex.Lock()
	delete(store.writeStateCache, id)
	store.writeStateCacheMutex.Unlock()
}

func (store *Store) sessionPath(id session.ID) string {
	return filepath.Join(store.directory, sessionFilename(id))
}

func sessionFilename(id session.ID) string {
	return string(id) + sessionFileSuffix
}

func publishFile(directory, target string, data []byte) error {
	return publishWith(directory, target, bytesWriter(data))
}

func bytesWriter(data []byte) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	}
}

func publishWith(directory, target string, write func(io.Writer) error) (err error) {
	temporary, err := os.CreateTemp(directory, ".session-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary session file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		if temporaryPath == "" {
			return
		}
		removeErr := os.Remove(temporaryPath)
		if removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()

	if err := persistTemporary(temporary, write); err != nil {
		return err
	}

	if err := os.Rename(temporaryPath, target); err != nil {
		return fmt.Errorf("publish session file: %w", err)
	}
	temporaryPath = ""
	return syncDirectory(directory)
}

func appendFile(path string, committedSize int64, data []byte) (err error) {
	file, info, err := openRegular(path, os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return fmt.Errorf("open session log for append: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close session log: %w", closeErr))
		}
	}()
	if info.Size() < committedSize {
		return fmt.Errorf("session log shorter than committed size %d", committedSize)
	}
	if info.Size() > committedSize {
		if err := checkIncompleteTail(path, info, committedSize); err != nil {
			return fmt.Errorf("verify incomplete session record: %w", err)
		}
		if err := file.Truncate(committedSize); err != nil {
			return fmt.Errorf("discard incomplete session record: %w", err)
		}
	}
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("append session record: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync session log: %w", err)
	}
	return nil
}

func persistTemporary(file *os.File, write func(io.Writer) error) (err error) {
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close temporary session file: %w", closeErr))
		}
	}()
	if err := write(file); err != nil {
		return fmt.Errorf("write temporary session file: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync temporary session file: %w", err)
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open session store directory for sync: %w", err)
	}
	return syncDirectoryFile(directory)
}

func syncDirectoryFile(directory *os.File) (err error) {
	defer func() {
		if closeErr := directory.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close session store directory: %w", closeErr))
		}
	}()
	if err := directory.Sync(); err != nil {
		return fmt.Errorf("sync session store directory: %w", err)
	}
	return nil
}

func validateSessionID(id session.ID) error {
	name := string(id)
	if name == "" {
		return fmt.Errorf("session ID is empty")
	}
	for _, character := range name {
		if character >= 'a' && character <= 'z' ||
			character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' ||
			character == '-' {
			continue
		}
		return fmt.Errorf("session ID %q must contain only ASCII letters, digits, and dashes", id)
	}
	return nil
}
