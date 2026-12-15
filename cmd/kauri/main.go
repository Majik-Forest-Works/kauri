// Command kauri keeps local mirrors of git repositories up to date.
package main

import (
	"os"

	"github.com/Majik-Forest-Works/kauri/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(cli.Main(version))
}
