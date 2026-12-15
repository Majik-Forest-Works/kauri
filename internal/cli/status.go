package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/humanize"
	"github.com/Majik-Forest-Works/kauri/internal/state"
)

func (a *App) statusCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show how up to date each mirror is",
		Long: "Show how up to date each mirror is.\n\n" +
			"Exits with status 0 when every repository is healthy and 1 when any is failing,\n" +
			"stale or has never been synced. A repository whose host was unreachable on the\n" +
			"last sync counts as healthy until it becomes stale.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := a.load()
			if err != nil {
				return err
			}
			report, err := a.svc.Status(e)
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(a.Stdout)
				enc.SetIndent("", "  ")
				if err := enc.Encode(report); err != nil {
					return err
				}
			} else {
				a.printStatus(report, a.Now())
			}
			if !report.Healthy {
				return ExitError{Code: 1}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the status as JSON")
	return cmd
}

func (a *App) printStatus(rep core.Report, now time.Time) {
	if rep.Problem != "" {
		a.printf("%s\n\n", rep.Problem)
	}
	if len(rep.Repos) == 0 {
		a.printf("No repositories yet. Add one with: kauri add <git-url>\n")
		return
	}

	switch {
	case rep.SyncRunning:
		a.printf("A sync is running now.\n\n")
	case rep.LastRun != nil:
		how := "manual"
		if rep.LastRun.Scheduled {
			how = "scheduled"
		}
		a.printf("Last sync %s (%s).\n\n", humanize.Ago(rep.LastRun.Started, now), how)
	}

	w := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "REPO\tSTATUS\tLAST SYNC\tBRANCH\tLATEST COMMIT")
	for _, r := range rep.Repos {
		branch, commit := "-", "-"
		if r.DefaultBranch != "" {
			branch = r.DefaultBranch
		}
		if !r.HeadCommitTime.IsZero() {
			commit = humanize.Ago(r.HeadCommitTime, now)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.Key, r.View.Text(), humanize.Ago(r.LastSuccess, now), branch, commit)
	}
	w.Flush()

	var problems []string
	for _, r := range rep.Repos {
		if r.LastError != "" && r.Status != state.StatusOK {
			problems = append(problems, fmt.Sprintf("  %s: %s", r.Key, r.LastError))
		}
	}
	if len(problems) > 0 {
		a.printf("\nErrors:\n%s\n", strings.Join(problems, "\n"))
	}
}
