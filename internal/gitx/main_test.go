package gitx

import (
	"os"
	"testing"
)

// TestMain keeps the developer's own git config, such as url.insteadOf or
// init.defaultObjectFormat, from changing the tests' outcome.
func TestMain(m *testing.M) {
	os.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}
