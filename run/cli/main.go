// Package cli implements the uagent command for both installation paths.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"
)

const (
	exitOK        = 0
	exitFailed    = 1
	exitUsage     = 2
	exitDiskLimit = 3
	exitTimeout   = 124
	exitInterrupt = 130
)

// Main runs the command with the supplied build version and exits.
// Pass "dev" to use the module version from go install.
func Main(version string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := newApp(version).Run(ctx, os.Args)
	stop()
	os.Exit(exitCode(err))
}

// exitCode maps the app error to a process exit code and prints it once.
func exitCode(err error) int {
	if err == nil {
		return exitOK
	}
	code := exitFailed
	var exitErr cli.ExitCoder
	switch {
	case errors.As(err, &exitErr):
		code = exitErr.ExitCode()
	case errors.Is(err, harness.ErrPreflightBlocked), errors.Is(err, harness.ErrSessionBusy):
		code = exitUsage
	}
	if msg := err.Error(); msg != "" {
		fmt.Fprintf(os.Stderr, "%s %s\n", PaletteFor(os.Stderr).Red("uagent:"), msg)
	}

	return code
}

func statusExitCode(status core.Status) int {
	switch status {
	case core.StatusOK:
		return exitOK
	case core.StatusTimeout:
		return exitTimeout
	case core.StatusInterrupted:
		return exitInterrupt
	case core.StatusDiskLimit:
		return exitDiskLimit
	case core.StatusFailed:
	}

	return exitFailed
}

func buildVersion(version string) string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}

	return version
}
