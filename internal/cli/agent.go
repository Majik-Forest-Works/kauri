package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Majik-Forest-Works/kauri/internal/agent"
	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/logging"
)

func (a *App) agentCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Manage the launchd job that syncs on a schedule",
		Long: "Manage the launchd job that runs `kauri sync` on a schedule.\n\n" +
			"The job syncs every `interval` (see `kauri config`). It checks every 5 minutes,\n" +
			"at login and right after it is installed whether a sync is due, so a sync\n" +
			"missed while the Mac was asleep runs soon after it wakes.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}

	install := &cobra.Command{
		Use:   "install",
		Short: "Install (or update) the launchd job and start it",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			spec, err := a.svc.InstallAgent(cmd.Context(), e)
			if err != nil {
				return err
			}
			a.printf("Installed the launchd job %s.\n", agent.Label)
			a.printf("It syncs every %s, using %s.\n",
				config.FormatDuration(time.Duration(e.Config.Interval)), spec.Program)
			a.printf("It checks every %s, at login and now whether a sync is due, so a sync missed during sleep runs soon after waking.\n",
				config.FormatDuration(spec.Every))
			if len(e.Repos) == 0 {
				a.printf("There are no repositories yet. Add one with: kauri add <git-url>\n")
			}
			a.printf("Log: %s\n", filepath.Join(filepath.Dir(spec.LogFile), logging.FileName))
			return nil
		},
	}

	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Stop and remove the launchd job",
		Long:  "Stop and remove the launchd job. Mirrors, settings and logs are kept.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			removed, err := a.svc.UninstallAgent(cmd.Context())
			if err != nil {
				return err
			}
			if !removed {
				a.printf("The launchd job is not installed.\n")
				return nil
			}
			a.printf("Removed the launchd job %s. Mirrors and settings are kept.\n", agent.Label)
			return nil
		},
	}

	status := &cobra.Command{
		Use:   "status",
		Short: "Show whether the launchd job is installed and running",
		Long: "Show whether the launchd job is installed and running.\n\n" +
			"Exits with status 1 if the job is not loaded or needs reinstalling.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			st, err := a.svc.AgentStatus(cmd.Context(), e)
			if err != nil {
				return err
			}
			a.printAgentStatus(st, e)
			if !st.Healthy() {
				return ExitError{Code: 1}
			}
			return nil
		},
	}

	cmd.AddCommand(install, uninstall, status)
	return cmd
}

func (a *App) printAgentStatus(st core.AgentState, e *core.Env) {
	yesNo := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	loaded := yesNo(st.Loaded)
	if st.Running {
		loaded += " (a sync is running now)"
	}

	w := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "Job:\t%s\n", agent.Label)
	fmt.Fprintf(w, "Plist:\t%s\n", st.PlistPath)
	fmt.Fprintf(w, "Installed:\t%s\n", yesNo(st.Installed))
	fmt.Fprintf(w, "Loaded:\t%s\n", loaded)
	if st.Installed && st.PlistErr == nil {
		fmt.Fprintf(w, "Syncs every:\t%s, and at login (checks every %s)\n",
			config.FormatDuration(time.Duration(e.Config.Interval)), config.FormatDuration(st.Plist.Every))
		fmt.Fprintf(w, "Program:\t%s\n", st.Plist.Program)
	}
	if st.Loaded {
		last := st.LastExitCode
		if last == "" {
			last = "unknown"
		}
		fmt.Fprintf(w, "Runs since loaded:\t%d (last exit code %s)\n", st.Runs, last)
	}
	fmt.Fprintf(w, "Log:\t%s\n", a.svc.LogPath())
	w.Flush()

	if !st.Installed && !st.Loaded {
		a.printf("\nThe job is not installed. Install it with: kauri agent install\n")
	}
	if len(st.Problems) > 0 {
		a.printf("\nProblems:\n  - %s\n", strings.Join(st.Problems, "\n  - "))
	}
}
