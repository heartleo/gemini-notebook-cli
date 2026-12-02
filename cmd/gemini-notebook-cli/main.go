package main

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"

	"github.com/heartleo/gemini-notebook-cli/internal/cli"
)

// _version is set by release builds using -ldflags=-X=main._version=VERSION.
// Left empty, the version comes from the module build info instead.
var _version string

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	info, ok := debug.ReadBuildInfo()
	code := cli.Execute(ctx, os.Args[1:], cli.Runtime{Version: resolveVersion(_version, info, ok)})
	cancel()
	os.Exit(code)
}

// resolveVersion returns the linker-injected version when there is one. A
// binary installed with `go install module@vX.Y.Z` carries no ldflags, so it
// falls back to the module version recorded in the build info.
func resolveVersion(injected string, info *debug.BuildInfo, ok bool) string {
	if injected != "" {
		return injected
	}
	if ok && info != nil && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
