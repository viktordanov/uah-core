package localfile

import (
	"bytes"
	"errors"
	"io"
	"os"
)

// Both the log and its optional checkpoint are regular files. Check the
// opened descriptor, not just the path. On Unix openLocal also rejects
// final symlinks and never waits on the other end of a named pipe.
func openRegular(path string, flags int) (*os.File, os.FileInfo, error) {
	file, err := openLocal(path, flags)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && info.Mode().IsRegular() {
		return file, info, nil
	}
	_ = file.Close()
	if err == nil {
		err = &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	return nil, nil, err
}

// Files opened read-only have no buffered writes to flush. Readers
// already report read failures and check any explicit sync separately.
func closeReader(file *os.File) {
	_ = file.Close()
}

// A file may have been replaced, rewritten or extended between runs.
// Only callers that still own the same log version can reuse its offsets.
func sameLog(current, saved os.FileInfo) bool {
	return saved != nil && current.Mode().IsRegular() && os.SameFile(current, saved) &&
		current.Size() == saved.Size() && current.ModTime().Equal(saved.ModTime())
}

// CommittedSize returns the end of the last complete JSONL record.
// The caller supplies the observed log size and holds the session lock.
// Read backwards so a crash with a large partial record costs bounded memory.
func CommittedSize(r io.ReaderAt, size int64) (int64, error) {
	var buf [4096]byte
	for end := size; end > 0; {
		start := max(0, end-int64(len(buf)))
		n, err := r.ReadAt(buf[:end-start], start)
		if err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return 0, nil
}

// An append from a stale head must never truncate another complete record.
// Most appends need no extra read. The append descriptor is write-only.
func checkIncompleteTail(path string, observed os.FileInfo, offset int64) error {
	file, current, err := openRegular(path, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer closeReader(file)
	if sameLog(current, observed) {
		end, err := CommittedSize(file, current.Size())
		if err != nil {
			return err
		}
		if end == offset {
			return nil
		}
	}
	return errors.New("session log changed before append")
}
