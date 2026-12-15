// Command kauri keeps local mirrors of git repositories up to date.
package main

import (
	"os"
	"runtime/debug"
	"strings"

	"github.com/Majik-Forest-Works/kauri/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(cli.Main(resolveVersion()))
}

// resolveVersion prefers the version set at build time, then the module
// version recorded by `go install …@v1.2.3`, without the "v" either way.
func resolveVersion() string {
	v := version
	if v == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			v = info.Main.Version
		}
	}
	return strings.TrimPrefix(v, "v")
}
