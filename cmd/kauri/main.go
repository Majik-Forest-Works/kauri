// Command kauri keeps local mirrors of git repositories up to date.
package main

import (
	"os"
	"runtime/debug"

	"github.com/Majik-Forest-Works/kauri/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(cli.Main(resolveVersion()))
}

// resolveVersion prefers the version set at build time, then the module
// version recorded by `go install …@v1.2.3`.
func resolveVersion() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return version
}
