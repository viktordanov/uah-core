package localfile

import "os"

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
