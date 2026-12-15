// Package gitx runs the user's git command for Kauri: never waiting for input
// unless asked to, with a timeout, and with failures classified so that a host
// being unreachable can be told apart from a problem that needs attention.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Kind classifies a git failure.
type Kind int

const (
	KindOther   Kind = iota // needs attention: authentication, missing repository, disk...
	KindNetwork             // the host could not be reached or the command timed out
)

// Error is a failed git command.
type Error struct {
	Args   []string
	Stderr string
	Err    error
	Kind   Kind
}

func (e *Error) Error() string {
	msg := Summary(e.Stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("git %s: %s", firstArg(e.Args), msg)
}

func (e *Error) Unwrap() error { return e.Err }

// IsNetwork reports whether err is a git failure caused by the network.
func IsNetwork(err error) bool {
	var ge *Error
	return errors.As(err, &ge) && ge.Kind == KindNetwork
}

func firstArg(args []string) string {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-C", "-c":
			i++
		default:
			return args[i]
		}
	}
	return ""
}

// networkErrors are lower-cased fragments of git, ssh and curl messages that
// mean the remote could not be reached at all.
var networkErrors = []string{
	"could not resolve hostname",
	"could not resolve host",
	"name or service not known",
	"nodename nor servname provided",
	"temporary failure in name resolution",
	"network is unreachable",
	"no route to host",
	"connection timed out",
	"operation timed out",
	"connection refused",
	"connection reset by peer",
	"kex_exchange_identification",
	"failed to connect to",
	"couldn't connect to server",
	"could not connect to server",
	"the requested url returned error: 502",
	"the requested url returned error: 503",
	"the requested url returned error: 504",
}

// Classify returns the kind of failure described by git's stderr.
func Classify(stderr string) Kind {
	s := strings.ToLower(stderr)
	for _, frag := range networkErrors {
		if strings.Contains(s, frag) {
			return KindNetwork
		}
	}
	return KindOther
}

// Summary picks the most useful line of git's stderr for a one-line message.
func Summary(stderr string) string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(stderr, "\r", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	// A line naming the cause beats git's generic "fatal: Could not read from
	// remote repository."; otherwise prefer the first fatal/error line.
	for _, l := range lines {
		if Classify(l) == KindNetwork || isCause(l) {
			return l
		}
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "fatal: ") || strings.HasPrefix(l, "error: ") {
			return strings.TrimPrefix(strings.TrimPrefix(l, "fatal: "), "error: ")
		}
	}
	return lines[0]
}

var causes = []string{"permission denied", "host key verification failed", "repository not found"}

func isCause(line string) bool {
	lower := strings.ToLower(line)
	for _, c := range causes {
		if strings.Contains(lower, c) {
			return true
		}
	}
	return false
}

// Runner runs git commands.
type Runner struct {
	// Git is the git executable; "git" (looked up in PATH) when empty.
	Git string
	// Timeout limits each command. Zero means no limit.
	Timeout time.Duration

	sshOnce sync.Once
	sshCmd  string
}

// Options change how a single command runs.
type Options struct {
	// Interactive attaches the terminal so ssh can ask about unknown host keys
	// and git can show progress. Without it nothing can wait for input.
	Interactive bool
}

func (r *Runner) git() string {
	if r.Git != "" {
		return r.Git
	}
	return "git"
}

// sshCommand is the ssh command the user's git would use, with batch mode
// added so that ssh fails instead of prompting. Empty means leave it alone.
func (r *Runner) sshCommand(interactive bool) string {
	r.sshOnce.Do(func() {
		if os.Getenv("GIT_SSH") != "" {
			return // a custom GIT_SSH program does not take ssh options
		}
		base := os.Getenv("GIT_SSH_COMMAND")
		if base == "" {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, r.git(), "config", "--get", "core.sshCommand").Output()
			if err == nil {
				base = strings.TrimSpace(string(out))
			}
		}
		if base == "" {
			base = "ssh"
		}
		r.sshCmd = base
	})
	if r.sshCmd == "" {
		return ""
	}
	if interactive {
		return r.sshCmd + " -o ConnectTimeout=30"
	}
	return r.sshCmd + " -o BatchMode=yes -o ConnectTimeout=30"
}

func (r *Runner) env(interactive bool) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE",
			"GIT_SSH_COMMAND", "LC_ALL", "LANGUAGE":
			continue
		}
		env = append(env, kv)
	}
	// English messages, so that Classify understands them.
	env = append(env, "LC_ALL=C", "LANGUAGE=C")
	if ssh := r.sshCommand(interactive); ssh != "" {
		env = append(env, "GIT_SSH_COMMAND="+ssh)
	}
	if !interactive {
		env = append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=", "SSH_ASKPASS=")
	}
	return env
}

// Run runs git with args in dir (or the current directory when dir is empty)
// and returns its standard output.
func (r *Runner) Run(ctx context.Context, dir string, args ...string) (string, error) {
	return r.RunOpts(ctx, dir, Options{}, args...)
}

// RunOpts is Run with options.
func (r *Runner) RunOpts(ctx context.Context, dir string, opts Options, args ...string) (string, error) {
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}

	full := args
	if dir != "" {
		full = append([]string{"-C", dir}, args...)
	}
	cmd := exec.CommandContext(ctx, r.git(), full...)
	cmd.Env = r.env(opts.Interactive)
	cmd.WaitDelay = 5 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	if opts.Interactive {
		// The command stays in our process group so it may use the terminal.
		cmd.Stdin = os.Stdin
		cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)
	} else {
		cmd.Stderr = &stderr
		// Its own process group, so a timeout also kills ssh and helpers.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	}

	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}

	ge := &Error{Args: full, Stderr: stderr.String(), Err: err, Kind: Classify(stderr.String())}
	if ctxErr := ctx.Err(); ctxErr != nil {
		ge.Err = ctxErr
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			ge.Kind = KindNetwork
			ge.Stderr = fmt.Sprintf("timed out after %s", r.Timeout)
		} else {
			ge.Kind = KindOther
			ge.Stderr = "cancelled"
		}
	}
	return stdout.String(), ge
}

// IsBareRepo reports whether dir itself is a bare repository (not merely a
// directory inside some other repository).
func (r *Runner) IsBareRepo(ctx context.Context, dir string) bool {
	out, err := r.Run(ctx, dir, "rev-parse", "--is-bare-repository", "--absolute-git-dir")
	if err != nil {
		return false
	}
	lines := strings.Fields(out)
	if len(lines) != 2 || lines[0] != "true" {
		return false
	}
	return samePath(lines[1], dir)
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// Version returns git's version string, e.g. "git version 2.55.0".
func (r *Runner) Version(ctx context.Context) (string, error) {
	out, err := r.Run(ctx, "", "--version")
	return strings.TrimSpace(out), err
}
