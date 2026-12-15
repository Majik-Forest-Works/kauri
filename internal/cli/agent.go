package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Majik-Forest-Works/kauri/internal/agent"
	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/logging"
)

func (a *App) agentCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Manage the launchd job that syncs on a schedule",
		Long: "Manage the launchd job that runs `kauri sync` on a schedule.\n\n" +
			"The job runs every `interval` (see `kauri config`), once at login, and once\n" +
			"right after it is installed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}

	install := &cobra.Command{
		Use:   "install",
		Short: "Install (or update) the launchd job and start it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			spec, err := a.installAgent(cmd.Context(), e)
			if err != nil {
				return err
			}
			a.printf("Installed the launchd job %s.\n", agent.Label)
			a.printf("It runs %s sync every %s and at login, and is starting a sync now.\n",
				spec.Program, config.FormatDuration(spec.Every))
			if len(e.repos) == 0 {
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
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := a.agentManager()
			if err != nil {
				return err
			}
			st, err := m.Status(cmd.Context())
			if err != nil {
				return err
			}
			if !st.Installed && !st.Loaded {
				a.printf("The launchd job is not installed.\n")
				return nil
			}
			if err := m.Uninstall(cmd.Context()); err != nil {
				return err
			}
			a.log().Info("launchd job uninstalled")
			a.printf("Removed the launchd job %s. Mirrors and settings are kept.\n", agent.Label)
			return nil
		},
	}

	status := &cobra.Command{
		Use:   "status",
		Short: "Show whether the launchd job is installed and running",
		Long: "Show whether the launchd job is installed and running.\n\n" +
			"Exits with status 1 if the job is not loaded or needs reinstalling.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			m, err := a.agentManager()
			if err != nil {
				return err
			}
			st, err := m.Status(cmd.Context())
			if err != nil {
				return err
			}
			problems := a.agentProblems(e, st)
			a.printAgentStatus(st, problems)
			if !st.Loaded || len(problems) > 0 {
				return ExitError{Code: 1}
			}
			return nil
		},
	}

	cmd.AddCommand(install, uninstall, status)
	return cmd
}

// agentSpec describes the job for the current binary and config.
func (a *App) agentSpec(e *env) (agent.Spec, error) {
	program, err := a.Program()
	if err != nil {
		return agent.Spec{}, err
	}
	logDir, err := a.logDir()
	if err != nil {
		return agent.Spec{}, err
	}
	confDir, err := a.configDir()
	if err != nil {
		return agent.Spec{}, err
	}
	return agent.Spec{
		Program: program,
		Args:    []string{"sync", "--scheduled"},
		Every:   time.Duration(e.cfg.Interval),
		Env: map[string]string{
			"PATH":             agent.SearchPath(),
			"KAURI_CONFIG_DIR": confDir,
			"KAURI_LOG_DIR":    logDir,
		},
		LogFile: filepath.Join(logDir, logging.LaunchdLogName),
	}, nil
}

func (a *App) installAgent(ctx context.Context, e *env) (agent.Spec, error) {
	spec, err := a.agentSpec(e)
	if err != nil {
		return spec, err
	}
	m, err := a.agentManager()
	if err != nil {
		return spec, err
	}
	if err := m.Install(ctx, spec); err != nil {
		return spec, err
	}
	a.log().Info("launchd job installed", "program", spec.Program, "interval", config.FormatDuration(spec.Every))
	return spec, nil
}

// agentProblems lists reasons an installed job needs attention.
func (a *App) agentProblems(e *env, st agent.Status) []string {
	var problems []string
	switch {
	case !st.Installed && !st.Loaded:
		return nil
	case !st.Installed:
		return []string{"launchd has the job loaded but its plist is missing. Run `kauri agent install` to fix it."}
	case st.PlistErr != nil:
		return []string{fmt.Sprintf("The plist cannot be read (%v). Run `kauri agent install` to rewrite it.", st.PlistErr)}
	case !st.Loaded:
		problems = append(problems, "The plist exists but launchd has not loaded it. Run `kauri agent install` to load it.")
	}

	if want := time.Duration(e.cfg.Interval); st.Plist.Every != want {
		problems = append(problems, fmt.Sprintf("The job runs every %s but the config says %s. Run `kauri agent install` to update it.",
			config.FormatDuration(st.Plist.Every), config.FormatDuration(want)))
	}
	if st.Plist.Program != "" {
		if _, err := os.Stat(st.Plist.Program); errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, fmt.Sprintf("The job runs %s, which no longer exists. Run `kauri agent install` from the kauri you want it to use.", st.Plist.Program))
		} else if current, err := a.Program(); err == nil && current != st.Plist.Program {
			problems = append(problems, fmt.Sprintf("The job runs %s, but this is %s. Run `kauri agent install` if the job should use this one.", st.Plist.Program, current))
		}
	}
	if confDir, err := a.configDir(); err == nil && st.Plist.Env["KAURI_CONFIG_DIR"] != "" && st.Plist.Env["KAURI_CONFIG_DIR"] != confDir {
		problems = append(problems, fmt.Sprintf("The job uses the config in %s, but this command uses %s.", st.Plist.Env["KAURI_CONFIG_DIR"], confDir))
	}
	return problems
}

func (a *App) printAgentStatus(st agent.Status, problems []string) {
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
		fmt.Fprintf(w, "Runs every:\t%s, and at login\n", config.FormatDuration(st.Plist.Every))
		fmt.Fprintf(w, "Program:\t%s\n", st.Plist.Program)
	}
	if st.Loaded {
		last := st.LastExitCode
		if last == "" {
			last = "unknown"
		}
		fmt.Fprintf(w, "Runs since loaded:\t%d (last exit code %s)\n", st.Runs, last)
	}
	if dir, err := a.logDir(); err == nil {
		fmt.Fprintf(w, "Log:\t%s\n", filepath.Join(dir, logging.FileName))
	}
	w.Flush()

	if !st.Installed && !st.Loaded {
		a.printf("\nThe job is not installed. Install it with: kauri agent install\n")
	}
	if len(problems) > 0 {
		a.printf("\nProblems:\n  - %s\n", strings.Join(problems, "\n  - "))
	}
}

// reloadAgentIfInstalled rewrites and reloads the job after a setting it
// depends on changed. It does nothing if the job is not installed.
func (a *App) reloadAgentIfInstalled(ctx context.Context) error {
	m, err := a.agentManager()
	if err != nil {
		return err
	}
	st, err := m.Status(ctx)
	if err != nil {
		return err
	}
	if !st.Installed {
		return nil
	}
	e, err := a.load()
	if err != nil {
		return err
	}
	spec, err := a.installAgent(ctx, e)
	if err != nil {
		return fmt.Errorf("the setting was saved, but the launchd job could not be updated: %w", err)
	}
	a.printf("Updated the launchd job to run every %s.\n", config.FormatDuration(spec.Every))
	return nil
}
