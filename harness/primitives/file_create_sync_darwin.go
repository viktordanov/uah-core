package primitives

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// On Darwin, fsync hands data to the drive, which may still hold it in a
// volatile cache; F_FULLFSYNC empties that cache and takes milliseconds.
// These syncs use F_BARRIERFSYNC instead: the drive writes everything sent
// before the barrier before anything sent after it. A creation or a capture
// is therefore on disk whenever a later write to the same drive is, such as
// the session record that reports it. A power loss can drop the most recent
// writes, but never an earlier one while keeping a later one. A crash of the
// process loses nothing, as the kernel already holds the data.

func syncCreatedFile(file *os.File, parent *os.File) error {
	if err := fsync(file); err != nil {
		return fmt.Errorf("sync file: %w", err)
	}
	return syncCreatedDirectory(parent)
}

func syncCreatedDirectory(parent *os.File) error {
	if err := barrierSync(parent); err != nil {
		return fmt.Errorf("sync parent directory: %w", err)
	}
	return nil
}

func syncCapture(file *os.File) error {
	return barrierSync(file)
}

// barrierSync syncs the file and orders it before every later write.
func barrierSync(file *os.File) error {
	err := retryEINTR(func() error {
		_, err := unix.FcntlInt(file.Fd(), unix.F_BARRIERFSYNC, 0)
		return err
	})
	return barrierResult(err, file.Sync)
}

// barrierResult falls back to a full sync (file.Sync, F_FULLFSYNC, or a
// plain fsync where that is unsupported too) on a file system without
// barriers.
func barrierResult(err error, sync func() error) error {
	if errors.Is(err, unix.ENOTSUP) {
		return sync()
	}
	return err
}

func fsync(file *os.File) error {
	return retryEINTR(func() error {
		return unix.Fsync(int(file.Fd()))
	})
}
