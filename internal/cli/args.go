package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// Argument validators whose errors name what is missing or extra and end with
// the command's usage line.

func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		switch {
		case len(args) < n:
			return usageError(cmd, "missing "+strings.Join(argNames(cmd)[len(args):], " "))
		case len(args) > n:
			return usageError(cmd, fmt.Sprintf("unexpected argument %q", args[n]))
		}
		return nil
	}
}

func maxArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > n {
			return usageError(cmd, fmt.Sprintf("unexpected argument %q", args[n]))
		}
		return nil
	}
}

func noArgs(cmd *cobra.Command, args []string) error { return maxArgs(0)(cmd, args) }

// argNames are the <placeholders> in the command's Use line.
func argNames(cmd *cobra.Command) []string {
	var names []string
	for _, f := range strings.Fields(cmd.Use)[1:] {
		if strings.HasPrefix(f, "<") {
			names = append(names, f)
		}
	}
	return names
}

// UsageError is a mistake in how kauri was called. It exits with status 2, so
// scripts can tell it from status 1, "needs attention".
type UsageError struct{ msg string }

func (e UsageError) Error() string { return e.msg }

func usageError(cmd *cobra.Command, msg string) error {
	return UsageError{fmt.Sprintf("%s\nUsage: %s", msg, cmd.UseLine())}
}
