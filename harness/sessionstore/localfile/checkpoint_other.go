//go:build !unix

package localfile

import "os"

// Without a stable file identity use the ordinary replay path.
func fileIdentity(os.FileInfo) string { return "" }

func openLocal(path string, flag int) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	return os.OpenFile(path, flag, 0)
}
