package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/gitx"
	"github.com/Majik-Forest-Works/kauri/internal/humanize"
	"github.com/Majik-Forest-Works/kauri/internal/lock"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
	"github.com/Majik-Forest-Works/kauri/internal/syncer"
)

func (a *App) addCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "add <git-url>",
		Short: "Clone a repository's mirror and add it to the list",
		Long: "Clone a repository's mirror and add it to the list.\n\n" +
			"The first clone runs in the foreground, so ssh can ask you to accept an unknown\n" +
			"host key. The repository is only added once the clone has succeeded.",
		Example: "  kauri add git@github.com:acme/shop.git\n  kauri add git@gitlab.client.com:team/app.git",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := repo.Parse(args[0])
			if err != nil {
				return err
			}
			e, err := a.load()
			if err != nil {
				return err
			}
			// Check for a duplicate before spending time on the clone.
			if err := e.cfg.Add(r); err != nil {
				return err
			}

			s := a.syncer(e)
			path := s.MirrorPath(r)
			a.printf("Cloning %s into %s\n", r.Key(), path)
			res := s.Clone(cmd.Context(), r, a.Interactive())
			if res.Err != nil {
				if cmd.Context().Err() != nil {
					return ExitError{Code: 130}
				}
				a.log().Warn("add failed", "repo", r.Key(), "url", r.URL, "error", res.Err)
				return fmt.Errorf("could not clone %s: %w%s", r.Key(), res.Err, hint(res.Err))
			}

			if err := config.Update(a.configPath(), func(c *config.Config) error { return c.Add(r) }); err != nil {
				return err
			}
			s.Record(res)
			a.log().Info("repo added", "repo", r.Key(), "url", r.URL, "path", path)

			a.printf("Added %s\n", r.Key())
			if res.DefaultBranch != "" {
				a.printf("  default branch %s, latest commit %s\n", res.DefaultBranch, humanize.Ago(res.HeadCommitTime, a.Now()))
			}
			return nil
		},
	}
}

// hint suggests a fix for common failures.
func hint(err error) string {
	msg := strings.ToLower(err.Error())
	var ge *gitx.Error
	if errors.As(err, &ge) {
		msg = strings.ToLower(ge.Stderr)
	}
	switch {
	case strings.Contains(msg, "host key verification failed"):
		return "\nssh does not know this host's key yet. Run `kauri add` from a terminal, or connect once with ssh to accept it."
	case strings.Contains(msg, "permission denied"):
		return "\nCheck that your SSH key has access to this repository."
	case strings.Contains(msg, "repository not found"), strings.Contains(msg, "does not appear to be a git repository"):
		return "\nCheck the URL, and that your account has access to the repository."
	}
	return ""
}

func (a *App) removeCommand() *cobra.Command {
	var del, yes bool
	cmd := &cobra.Command{
		Use:   "remove <repo>",
		Short: "Stop syncing a repository",
		Long: "Stop syncing a repository. Its mirror stays on disk unless --delete is given.\n\n" +
			"<repo> is the repository's key or any unique ending of it, e.g. \"shop\" or \"acme/shop\".",
		Aliases: []string{"rm"},
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			r, err := repo.Find(e.repos, args[0])
			if err != nil {
				return err
			}
			path := r.MirrorPath(e.root)

			if del {
				if !yes {
					if !a.Interactive() {
						return errors.New("refusing to delete without confirmation; pass --yes")
					}
					if !a.confirm(fmt.Sprintf("Delete %s?", path)) {
						a.printf("Nothing removed.\n")
						return nil
					}
				}
				// Don't delete a mirror while a sync may be writing to it.
				l, err := lock.TryAcquire(a.syncLockPath())
				if errors.Is(err, lock.ErrHeld) {
					return errors.New("a sync is running; try again when it has finished")
				} else if err != nil {
					return err
				}
				defer l.Release()
			}

			if err := config.Update(a.configPath(), func(c *config.Config) error {
				if !c.Remove(r.Key()) {
					return fmt.Errorf("%s is not in the config", r.Key())
				}
				return nil
			}); err != nil {
				return err
			}
			if err := state.Update(a.statePath(), func(s *state.State) {
				delete(s.Repos, r.Key())
				s.SetInProgress(r.Key(), false)
			}); err != nil {
				return err
			}
			a.printf("Removed %s\n", r.Key())
			a.log().Info("repo removed", "repo", r.Key(), "delete", del)

			if !del {
				if _, err := os.Stat(path); err == nil {
					a.printf("The mirror is still at %s\n", path)
				}
				return nil
			}
			if err := a.deleteMirror(cmd, e.root, path); err != nil {
				return err
			}
			a.printf("Deleted %s\n", path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&del, "delete", false, "also delete the mirror from disk")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

// deleteMirror removes a mirror, but only if it really is a bare repository
// inside root, then removes parent directories left empty.
func (a *App) deleteMirror(cmd *cobra.Command, root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("refusing to delete %s: it is not inside %s", path, root)
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if !(&gitx.Runner{}).IsBareRepo(cmd.Context(), path) {
		return fmt.Errorf("refusing to delete %s: it is not a bare git repository", path)
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	for dir := filepath.Dir(path); dir != root && strings.HasPrefix(dir, root); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // fails when not empty
			break
		}
	}
	return nil
}

func (a *App) listCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "List repositories and their mirror paths",
		Aliases: []string{"ls"},
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			if len(e.repos) == 0 {
				a.printf("No repositories yet. Add one with: kauri add <git-url>\n")
				return nil
			}
			w := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "REPO\tMIRROR")
			for _, r := range e.repos {
				fmt.Fprintf(w, "%s\t%s\n", r.Key(), r.MirrorPath(e.root))
			}
			return w.Flush()
		},
	}
}

func (a *App) syncCommand() *cobra.Command {
	var scheduled bool
	cmd := &cobra.Command{
		Use:   "sync [repo...]",
		Short: "Bring mirrors up to date",
		Long: "Bring all mirrors, or the named ones, up to date. Missing mirrors are cloned.\n\n" +
			"Exits with status 1 if any repository could not be synced.",
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			repos := e.repos
			if len(args) > 0 {
				repos = nil
				seen := map[string]bool{}
				for _, q := range args {
					r, err := repo.Find(e.repos, q)
					if err != nil {
						return err
					}
					if !seen[r.Key()] {
						seen[r.Key()] = true
						repos = append(repos, r)
					}
				}
			}
			if len(repos) == 0 {
				if !scheduled {
					a.printf("No repositories yet. Add one with: kauri add <git-url>\n")
				}
				return nil
			}

			l, err := lock.TryAcquire(a.syncLockPath())
			if errors.Is(err, lock.ErrHeld) {
				if scheduled {
					a.log().Info("scheduled sync skipped: a sync is already running")
					return nil // the run already in progress does the work
				}
				return errors.New("a sync is already running")
			} else if err != nil {
				return err
			}
			defer l.Release()

			if len(args) == 0 {
				keys := make([]string, len(e.repos))
				for i, r := range e.repos {
					keys[i] = r.Key()
				}
				if err := state.Update(a.statePath(), func(s *state.State) { s.Retain(keys) }); err != nil {
					return err
				}
			}

			opts := syncer.RunOptions{Scheduled: scheduled}
			if !scheduled {
				opts.OnResult = a.printResult
			}
			results := a.syncer(e).Run(cmd.Context(), repos, opts)

			if cmd.Context().Err() != nil {
				return ExitError{Code: 130}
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
	}
}

func (a *App) pathCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "path <repo>",
		Short: "Print a mirror's path",
		Long: "Print a mirror's path, for example to add it as a remote:\n\n" +
			"  git remote add kauri \"$(kauri path shop)\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			r, err := repo.Find(e.repos, args[0])
			if err != nil {
				return err
			}
			a.printf("%s\n", r.MirrorPath(e.root))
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
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	get := &cobra.Command{
		Use:       "get [setting]",
		Short:     "Show settings",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: config.Keys,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			if len(args) == 1 {
				v, err := e.cfg.Get(args[0])
				if err != nil {
					return err
				}
				a.printf("%s\n", v)
				return nil
			}
			w := tabwriter.NewWriter(a.Stdout, 0, 4, 1, ' ', 0)
			for _, k := range config.Keys {
				v, _ := e.cfg.Get(k)
				fmt.Fprintf(w, "%s\t= %s\n", k, v)
			}
			w.Flush()
			a.printf("\nConfig file: %s\n", a.configPath())
			return nil
		},
	}

	set := &cobra.Command{
		Use:       "set <setting> <value>",
		Short:     "Change a setting",
		Example:   "  kauri config set interval 30m\n  kauri config set root ~/Mirrors",
		Args:      cobra.ExactArgs(2),
		ValidArgs: config.Keys,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			if err := config.Update(a.configPath(), func(c *config.Config) error {
				return c.Set(args[0], args[1])
			}); err != nil {
				return err
			}
			after, err := a.load()
			if err != nil {
				return err
			}
			v, _ := after.cfg.Get(args[0])
			a.printf("%s = %s\n", args[0], v)

			if args[0] == "interval" {
				if err := a.reloadAgentIfInstalled(cmd.Context()); err != nil {
					return err
				}
			}
			if args[0] == "root" && after.root != e.root {
				if entries, err := os.ReadDir(e.root); err == nil && len(entries) > 0 {
					a.printf("Mirrors in %s were not moved. Move them to %s yourself,\n"+
						"or the next sync will clone them again there.\n", e.root, after.root)
				}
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
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a.printf("kauri %s\n", a.Version)
			return nil
		},
	}
}
