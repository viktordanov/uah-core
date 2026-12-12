//go:build !unix

package localfile

import "os"

// Without a stable file identity use the ordinary replay path.
func fileIdentity(os.FileInfo) string { return "" }
