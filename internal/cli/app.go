// Package cli implements Kauri's command-line interface over package core.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Majik-Forest-Works/kauri/internal/agent"
	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/tui"
)

// App holds what the commands share. Fields left empty get sensible defaults.
type App struct {
	ConfigDir string
	LogDir    string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	Now       func() time.Time
	Version   string
	// Interactive says whether a person is at the terminal. Nil means: check stdin.
	Interactive func() bool
	// Agent manages the launchd job. Nil means the real launchd.
	Agent *agent.Manager
	// Program returns the path the launchd job should run. Nil means agent.ResolveProgram.
	Program func() (string, error)
	// RunTUI starts the TUI. Nil means tui.Run.
	RunTUI func(ctx context.Context, svc *core.Service) error

	svc *core.Service
}

// ExitError ends the program with Code without printing anything more.
type ExitError struct{ Code int }

func (e ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// Main runs the CLI with the process's arguments and returns the exit code.
// Interrupted by a signal, it stops what it is doing and exits with 128 plus
// the signal's number, as shells do.
func Main(version string) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	var got atomic.Int32
	go func() {
		if sig, ok := <-sigs; ok {
			got.Store(int32(sig.(syscall.Signal)))
			cancel()
		}
	}()

	app := &App{Version: version}
	code := app.Execute(ctx, os.Args[1:])
	if sig := got.Load(); sig != 0 && code == ExitInterrupted {
		return 128 + int(sig)
	}
	return code
}

// ExitInterrupted is the exit code of a command stopped by Ctrl-C.
const ExitInterrupted = 130

// Execute runs the CLI with args and returns the exit code.
func (a *App) Execute(ctx context.Context, args []string) int {
	a.defaults()
	defer a.svc.Close()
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
	var usage UsageError
	if errors.As(err, &usage) || strings.HasPrefix(err.Error(), "unknown command") {
		fmt.Fprintf(a.Stderr, "kauri: %v\n", err)
		return 2
	}
	if changesSomething(args) && a.svc.Init() == nil {
		logged := make([]string, len(args))
		for i, arg := range args {
			logged[i] = repo.Redact(arg)
		}
		a.svc.Log().Error("command failed", "args", strings.Join(logged, " "), "error", err)
	}
	fmt.Fprintf(a.Stderr, "kauri: %v\n", err)
	return 1
}

// changesSomething reports whether the command can change something, and so
// logs. Read-only commands never create the log file.
func changesSomething(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		switch a {
		case "add", "remove", "rm", "sync", "agent", "config":
			return true
		}
		return false
	}
	return false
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
	if a.RunTUI == nil {
		a.RunTUI = func(ctx context.Context, svc *core.Service) error {
			return tui.Run(ctx, svc, a.Version)
		}
	}
	a.svc = &core.Service{
		ConfigDir: a.ConfigDir,
		LogDir:    a.LogDir,
		Agent:     a.Agent,
		Program:   a.Program,
		Now:       a.Now,
	}
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

// load reads the configuration.
func (a *App) load() (*core.Env, error) { return a.svc.Load() }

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
			"so you can still pull from them when GitHub or GitLab is down.\n\n" +
			"Run kauri without a command in a terminal to open the interactive view.",
		Version:       a.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !a.Interactive() || !isTerminal(os.Stdout) {
				return cmd.Help()
			}
			if err := a.svc.Init(); err != nil {
				return err
			}
			return a.RunTUI(cmd.Context(), a.svc)
		},
	}
	root.SetIn(a.Stdin)
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	root.CompletionOptions.HiddenDefaultCmd = true
	root.SetVersionTemplate("kauri {{.Version}}\n")
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return usageError(cmd, err.Error())
	})

	root.AddCommand(
		a.addCommand(),
		a.removeCommand(),
		a.listCommand(),
		a.syncCommand(),
		a.statusCommand(),
		a.pathCommand(),
		a.configCommand(),
		a.agentCommand(),
		a.versionCommand(),
	)
	return root
}
