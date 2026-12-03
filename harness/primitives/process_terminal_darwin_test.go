package primitives_test

import (
	"bytes"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openTestPTY returns a new pty's master and slave. The slave is opened with
// O_NOCTTY, so the test process does not take it as its terminal.
func openTestPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	descriptor, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open pty master: %v", err)
	}
	master := os.NewFile(uintptr(descriptor), "/dev/ptmx")
	t.Cleanup(func() { _ = master.Close() })
	for _, request := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(descriptor, request, 0); err != nil {
			t.Fatalf("prepare pty: %v", err)
		}
	}
	var name [128]byte
	if _, _, errno := unix.Syscall(
		unix.SYS_IOCTL,
		uintptr(descriptor),
		uintptr(unix.TIOCPTYGNAME),
		uintptr(unsafe.Pointer(&name[0])),
	); errno != 0 {
		t.Fatalf("pty slave name: %v", errno)
	}
	slavePath := string(name[:bytes.IndexByte(name[:], 0)])
	slave, err := os.OpenFile(slavePath, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open pty slave: %v", err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return master, slave
}
