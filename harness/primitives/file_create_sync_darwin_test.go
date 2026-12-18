//go:build darwin

package primitives

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBarrierResult(t *testing.T) {
	barrierErr := errors.New("barrier failed")
	fsyncErr := errors.New("fsync failed")
	tests := []struct {
		name      string
		err       error
		fsyncErr  error
		want      error
		wantFsync bool
	}{
		{name: "success"},
		{name: "unsupported", err: unix.ENOTSUP, wantFsync: true},
		{name: "unsupported fsync failure", err: unix.ENOTSUP, fsyncErr: fsyncErr, want: fsyncErr, wantFsync: true},
		{name: "failure", err: barrierErr, want: barrierErr},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			called := false
			err := barrierResult(test.err, func() error {
				called = true
				return test.fsyncErr
			})
			if !errors.Is(err, test.want) || (test.want == nil && err != nil) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
			if called != test.wantFsync {
				t.Fatalf("fsync called = %v, want %v", called, test.wantFsync)
			}
		})
	}
}
