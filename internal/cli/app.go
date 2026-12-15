// Package cli implements Kauri's command-line interface.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/gitx"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
	"github.com/Majik-Forest-Works/kauri/internal/syncer"
)

// SyncLockName is the lock file held for the whole of a sync run.
const SyncLockName = "kauri.lock"

// App holds what the commands share. Fields left empty get sensible defaults.
type App struct {
	ConfigDir string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	Now       func() time.Time
	Version   string
	// Interactive says whether a person is at the terminal. Nil means: check stdin.
	Interactive func() bool
}

// ExitError ends the program with Code without printing anything more.
type ExitError struct{ Code int }

func (e ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// Main runs the CLI with the process's arguments and returns the exit code.
func Main(version string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := &App{Version: version}
	return app.Execute(ctx, os.Args[1:])
}

// Execute runs the CLI with args and returns the exit code.
func (a *App) Execute(ctx context.Context, args []string) int {
	a.defaults()
	cmd := a.rootCommand()
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	var exit ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	fmt.Fprintf(a.Stderr, "kauri: %v\n", err)
	return 1
}

func (a *App) defaults() {
	if a.Stdin == nil {
		a.Stdin = os.Stdin
	}
	if a.Stdout == nil {
		a.Stdout = os.Stdout
	}
	if a.Stderr == nil {
		a.Stderr = os.Stderr
	}
	if a.Now == nil {
		a.Now = time.Now
	}
	if a.Version == "" {
		a.Version = "dev"
	}
	if a.Interactive == nil {
		a.Interactive = func() bool { return isTerminal(os.Stdin) }
	}
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

func (a *App) configDir() (string, error) {
	if a.ConfigDir != "" {
		return a.ConfigDir, nil
	}
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	a.ConfigDir = dir
	return dir, nil
}

func (a *App) path(name string) string {
	dir, err := a.configDir()
	if err != nil {
		// config.Dir only fails without a home directory; fall back to the
		// working directory rather than crashing.
		dir = "."
	}
	return filepath.Join(dir, name)
}

func (a *App) configPath() string   { return a.path(config.FileName) }
func (a *App) statePath() string    { return a.path(state.FileName) }
func (a *App) syncLockPath() string { return a.path(SyncLockName) }

// env is everything a command needs about the current configuration.
type env struct {
	cfg   *config.Config
	root  string
	repos []repo.Repo
}

func (a *App) load() (*env, error) {
	if _, err := a.configDir(); err != nil {
		return nil, err
	}
	cfg, err := config.Load(a.configPath())
	if err != nil {
		return nil, err
	}
	root, err := cfg.RootPath()
	if err != nil {
		return nil, err
	}
	repos, err := cfg.Repos()
	if err != nil {
		return nil, err
	}
	return &env{cfg: cfg, root: root, repos: repos}, nil
}

func (a *App) syncer(e *env) *syncer.Syncer {
	return &syncer.Syncer{
		Git:         &gitx.Runner{Timeout: time.Duration(e.cfg.Timeout)},
		Root:        e.root,
		Concurrency: e.cfg.Concurrency,
		StatePath:   a.statePath(),
		Now:         a.Now,
	}
}

// confirm asks a yes/no question, defaulting to no.
func (a *App) confirm(question string) bool {
	fmt.Fprintf(a.Stdout, "%s [y/N] ", question)
	line, _ := bufio.NewReader(a.Stdin).ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

func (a *App) printf(format string, args ...any) { fmt.Fprintf(a.Stdout, format, args...) }

func (a *App) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "kauri",
		Short: "Keep local mirrors of your git repositories up to date",
		Long: "Kauri keeps an up-to-date local copy of the git repositories you care about,\n" +
			"so you can still pull from them when GitHub or GitLab is down.",
		Version:       a.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	root.SetIn(a.Stdin)
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	root.CompletionOptions.HiddenDefaultCmd = true

	root.AddCommand(
		a.addCommand(),
		a.removeCommand(),
		a.listCommand(),
		a.syncCommand(),
		a.statusCommand(),
		a.pathCommand(),
		a.configCommand(),
		a.versionCommand(),
	)
	return root
}
