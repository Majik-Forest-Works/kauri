package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/humanize"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
	"github.com/Majik-Forest-Works/kauri/internal/syncer"
)

func (a *App) addCommand() *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "add <git-url>",
		Short: "Clone a repository's mirror and add it to the list",
		Long: "Clone a repository's mirror and add it to the list.\n\n" +
			"The first clone runs in the foreground, so ssh can ask you to accept an unknown\n" +
			"host key. The repository is only added once the clone has succeeded.",
		Example: "  kauri add git@github.com:acme/shop.git\n  kauri add git@gitlab.client.com:team/app.git",
		Args:    exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := a.add(cmd, args[0])
			if wait {
				// Started from the TUI: keep the output on screen until the
				// user has read it.
				if err != nil {
					fmt.Fprintf(a.Stderr, "kauri: %v\n", err)
				}
				a.printf("\nPress Enter to return to Kauri.")
				bufio.NewReader(a.Stdin).ReadString('\n')
				if err != nil {
					return ExitError{Code: 1}
				}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for Enter before exiting")
	cmd.Flags().MarkHidden("wait")
	return cmd
}

func (a *App) add(cmd *cobra.Command, url string) error {
	r, err := repo.Parse(url)
	if err != nil {
		return err
	}
	res, err := a.svc.Add(cmd.Context(), r, a.Interactive(), func(path string) {
		a.printf("Cloning %s into %s\n", r.Key(), path)
	})
	if err != nil {
		if cmd.Context().Err() != nil {
			return ExitError{Code: ExitInterrupted}
		}
		if res.Repo.URL == "" {
			return err // failed before cloning started, e.g. a duplicate
		}
		if hint := core.Hint(err); hint != "" {
			return fmt.Errorf("could not clone %s: %w\n%s", r.Key(), err, hint)
		}
		return fmt.Errorf("could not clone %s: %w", r.Key(), err)
	}
	a.printf("Added %s\n", r.Key())
	if res.DefaultBranch != "" {
		a.printf("  default branch %s, latest commit %s\n", res.DefaultBranch, humanize.Ago(res.HeadCommitTime, a.Now()))
	}
	return nil
}

func (a *App) removeCommand() *cobra.Command {
	var del, yes bool
	cmd := &cobra.Command{
		Use:   "remove <repo>",
		Short: "Stop syncing a repository",
		Long: "Stop syncing a repository. Its mirror stays on disk unless --delete is given.\n\n" +
			"<repo> is the repository's key or any unique ending of it, e.g. \"shop\" or \"acme/shop\".",
		Aliases: []string{"rm"},
		Args:    exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			r, err := e.Find(args[0])
			if err != nil {
				return err
			}
			path := r.MirrorPath(e.Root)

			if del && !yes {
				if !a.Interactive() {
					return errors.New("refusing to delete without confirmation; pass --yes")
				}
				if !a.confirm(fmt.Sprintf("Delete %s?", path)) {
					a.printf("Nothing removed.\n")
					return nil
				}
			}
			if err := a.svc.Remove(cmd.Context(), e, r, del); err != nil {
				return err
			}
			a.printf("Removed %s\n", r.Key())
			if del {
				a.printf("Deleted %s\n", path)
			} else if _, err := os.Stat(path); err == nil {
				a.printf("The mirror is still at %s\n", path)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&del, "delete", false, "also delete the mirror from disk")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

func (a *App) listCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "List repositories and their mirror paths",
		Aliases: []string{"ls"},
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			if len(e.Repos) == 0 {
				a.printf("No repositories yet. Add one with: kauri add <git-url>\n")
				return nil
			}
			w := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "REPO\tMIRROR")
			for _, r := range e.Repos {
				fmt.Fprintf(w, "%s\t%s\n", r.Key(), r.MirrorPath(e.Root))
			}
			return w.Flush()
		},
	}
}

func (a *App) syncCommand() *cobra.Command {
	var scheduled, allowEmpty bool
	cmd := &cobra.Command{
		Use:   "sync [repo...]",
		Short: "Bring mirrors up to date",
		Long: "Bring all mirrors, or the named ones, up to date. Missing mirrors are cloned.\n\n" +
			"If an origin has no branches or tags left but its mirror has some, the mirror is\n" +
			"kept and the sync fails, as that is more often an accident than a wish. Use\n" +
			"--allow-empty to empty the mirror too.\n\n" +
			"Exits with status 1 if any repository could not be synced.",
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			var repos []repo.Repo // nil means all
			if len(args) > 0 {
				seen := map[string]bool{}
				for _, q := range args {
					r, err := e.Find(q)
					if err != nil {
						return err
					}
					if !seen[r.Key()] {
						seen[r.Key()] = true
						repos = append(repos, r)
					}
				}
			}
			if len(e.Repos) == 0 {
				if !scheduled {
					a.printf("No repositories yet. Add one with: kauri add <git-url>\n")
				}
				return nil
			}

			if scheduled && !a.svc.ScheduledDue(e) {
				return nil // launchd checks often; most checks find nothing due
			}
			opts := syncer.RunOptions{Scheduled: scheduled}
			if !scheduled {
				opts.OnResult = a.printResult
			}
			opts.AllowEmptyOrigin = allowEmpty
			results, err := a.svc.Sync(cmd.Context(), e, repos, opts)
			if errors.Is(err, core.ErrSyncRunning) && scheduled {
				a.svc.Log().Info("scheduled sync skipped: a sync is already running")
				return nil // the run already in progress does the work
			}
			if errors.Is(err, core.ErrRootMissing) && scheduled {
				// Reported by `kauri status`; try again an interval later
				// rather than at every check.
				a.svc.Log().Warn("scheduled sync skipped", "error", err)
				a.svc.SkipScheduled()
				return nil
			}
			if err != nil {
				return err
			}

			if cmd.Context().Err() != nil {
				return ExitError{Code: ExitInterrupted}
			}
			if scheduled {
				return nil
			}
			failed := 0
			for _, r := range results {
				if r.Status != state.StatusOK {
					failed++
				}
			}
			if failed > 0 {
				a.printf("%d of %d repositories could not be synced.\n", failed, len(results))
				return ExitError{Code: 1}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&allowEmpty, "allow-empty", false, "let an origin with no branches or tags empty its mirror")
	cmd.Flags().BoolVar(&scheduled, "scheduled", false, "run as the scheduled job: quiet, and no error if a sync is already running")
	cmd.Flags().MarkHidden("scheduled")
	return cmd
}

func (a *App) printResult(r syncer.Result) {
	switch {
	case r.Err == nil:
		verb := "synced"
		if r.Cloned {
			verb = "cloned"
		}
		a.printf("✓ %s %s (%s)\n", r.Repo.Key(), verb, humanize.Duration(r.Duration))
	default:
		a.printf("✗ %s %s: %v\n", r.Repo.Key(), r.Status, r.Err)
		if hint := core.Hint(r.Err); hint != "" && !r.Skipped {
			a.printf("  %s\n", hint)
		}
	}
}

func (a *App) pathCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "path <repo>",
		Short: "Print a mirror's path",
		Long: "Print a mirror's path, for example to add it as a remote:\n\n" +
			"  git remote add kauri \"$(kauri path shop)\"",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			r, err := e.Find(args[0])
			if err != nil {
				return err
			}
			a.printf("%s\n", r.MirrorPath(e.Root))
			return nil
		},
	}
}

func (a *App) configCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Show or change settings",
		Long: "Show or change settings.\n\nSettings:\n" +
			"  root         where mirrors live (default " + config.DefaultRoot + ")\n" +
			"  interval     how often the scheduled sync runs (default 1h, minimum 5m)\n" +
			"  concurrency  repositories synced at the same time (default 4)\n" +
			"  timeout      limit for each git command (default 10m)\n" +
			"  stale_after  a repository without a successful sync for this long is stale (default 24h)",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	get := &cobra.Command{
		Use:       "get [setting]",
		Short:     "Show settings",
		Args:      maxArgs(1),
		ValidArgs: config.Keys,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			if len(args) == 1 {
				v, err := e.Config.Get(args[0])
				if err != nil {
					return err
				}
				a.printf("%s\n", v)
				return nil
			}
			w := tabwriter.NewWriter(a.Stdout, 0, 4, 1, ' ', 0)
			for _, k := range config.Keys {
				v, _ := e.Config.Get(k)
				fmt.Fprintf(w, "%s\t= %s\n", k, v)
			}
			w.Flush()
			a.printf("\nConfig file: %s\n", a.svc.ConfigPath())
			return nil
		},
	}

	set := &cobra.Command{
		Use:       "set <setting> <value>",
		Short:     "Change a setting",
		Example:   "  kauri config set interval 30m\n  kauri config set root ~/Mirrors",
		Args:      exactArgs(2),
		ValidArgs: config.Keys,
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := a.svc.Set(cmd.Context(), args[0], args[1])
			if res.Value != "" {
				a.printf("%s = %s\n", args[0], res.Value)
			}
			if err != nil {
				return err
			}
			if res.RootMoved {
				a.printf("Mirrors in %s were not moved. Move them to %s yourself,\n"+
					"or the next sync will clone them again there.\n", res.OldRoot, res.NewRoot)
			}
			return nil
		},
	}

	cmd.AddCommand(get, set)
	return cmd
}

func (a *App) versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print Kauri's version",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a.printf("kauri %s\n", a.Version)
			return nil
		},
	}
}
