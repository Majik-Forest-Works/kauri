// Package gitx runs the user's git command for Kauri: never waiting for input
// unless asked to, with time limits, and with failures classified so that a host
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
	"operation too slow", // curl: http.lowSpeedTime reached
	"not responding",     // ssh: "Timeout, server ... not responding."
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
	// Timeout limits each command. For transfers (Options.Transfer) it is
	// instead how long the connection may make no progress. Zero means no limit.
	Timeout time.Duration

	mu     sync.Mutex
	sshCmd map[string]string // the user's ssh command, by directory
}

// TransferLimit bounds a transfer that keeps making progress, however slowly,
// so that a stuck sync cannot hold the sync lock forever.
const TransferLimit = 6 * time.Hour

// AllowedProtocols are the only transports git may use for Kauri: no ext::,
// fd:: or other helpers, whatever a URL or the user's config says.
const AllowedProtocols = "ssh:https:http:git:file"

// Options change how a single command runs.
type Options struct {
	// Interactive attaches the terminal so ssh can ask about unknown host keys
	// and git can show progress. Without it nothing can wait for input.
	Interactive bool
	// Remote marks a command that contacts the remote, so it gets the ssh
	// options that make ssh fail instead of hanging or prompting.
	Remote bool
	// Transfer marks a fetch, which may take long on a big repository. It is
	// stopped when it stalls for Timeout rather than after Timeout in total,
	// up to TransferLimit.
	Transfer bool
}

func (r *Runner) git() string {
	if r.Git != "" {
		return r.Git
	}
	return "git"
}

// userSSH is the ssh command the user's git would use in dir, so that
// per-repository and conditional core.sshCommand settings keep working. Empty
// means a GIT_SSH program, which takes no ssh options, so leave it alone.
func (r *Runner) userSSH(dir string) string {
	if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") != "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if cmd, ok := r.sshCmd[dir]; ok {
		return cmd
	}
	base := os.Getenv("GIT_SSH_COMMAND")
	if base == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		args := []string{"config", "--get", "core.sshCommand"}
		if dir != "" {
			args = append([]string{"-C", dir}, args...)
		}
		cmd := exec.CommandContext(ctx, r.git(), args...)
		cmd.Env = r.baseEnv()
		if out, err := cmd.Output(); err == nil {
			base = strings.TrimSpace(string(out))
		}
	}
	if base == "" {
		base = "ssh"
	}
	if r.sshCmd == nil {
		r.sshCmd = map[string]string{}
	}
	r.sshCmd[dir] = base
	return base
}

// sshCommand adds Kauri's options to the user's ssh command: fail instead of
// prompting (unless interactive), give up on hosts that don't answer, and
// notice dead connections during transfers.
func (r *Runner) sshCommand(dir string, opts Options) string {
	base := r.userSSH(dir)
	if base == "" {
		return ""
	}
	cmd := base
	if !opts.Interactive {
		cmd += " -o BatchMode=yes"
	}
	cmd += " -o ConnectTimeout=30 -o ServerAliveInterval=15"
	if r.Timeout > 0 {
		cmd += fmt.Sprintf(" -o ServerAliveCountMax=%d", max(int(r.Timeout/(15*time.Second)), 2))
	}
	return cmd
}

// baseEnv is the environment without anything that would point git at
// another repository or change its language.
func (r *Runner) baseEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE",
			"GIT_SSH_COMMAND", "GIT_ALLOW_PROTOCOL", "LC_ALL", "LANGUAGE":
			continue
		}
		env = append(env, kv)
	}
	// English messages, so that Classify understands them.
	return append(env, "LC_ALL=C", "LANGUAGE=C", "GIT_ALLOW_PROTOCOL="+AllowedProtocols)
}

func (r *Runner) env(dir string, opts Options) []string {
	env := r.baseEnv()
	if opts.Remote {
		if ssh := r.sshCommand(dir, opts); ssh != "" {
			env = append(env, "GIT_SSH_COMMAND="+ssh)
		}
	}
	if !opts.Interactive {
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
	limit := r.Timeout
	var pre []string
	if opts.Transfer {
		limit = TransferLimit
		if r.Timeout > 0 {
			// Abort an https transfer that moves no data for Timeout. Servers
			// send keepalives while they prepare a large pack.
			pre = []string{"-c", "http.lowSpeedLimit=1", "-c", fmt.Sprintf("http.lowSpeedTime=%d", int(r.Timeout.Seconds()))}
		}
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}

	full := append(pre, args...)
	if dir != "" {
		full = append([]string{"-C", dir}, full...)
	}
	cmd := exec.CommandContext(ctx, r.git(), full...)
	cmd.Env = r.env(dir, opts)
	cmd.WaitDelay = 5 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	if opts.Interactive {
		// The command stays in our process group so it may use the terminal.
		cmd.Stdin = os.Stdin
		cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)
	} else {
		cmd.Stderr = &stderr
		// Its own process group, so stopping it also stops ssh and helpers.
		// SIGTERM first lets git remove its lock files; whatever is left after
		// WaitDelay is killed below.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	}

	err := cmd.Run()
	if !opts.Interactive && ctx.Err() != nil && cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err == nil {
		return stdout.String(), nil
	}

	ge := &Error{Args: full, Stderr: stderr.String(), Err: err, Kind: Classify(stderr.String())}
	if ctxErr := ctx.Err(); ctxErr != nil {
		ge.Err = ctxErr
		switch {
		case !errors.Is(ctxErr, context.DeadlineExceeded):
			ge.Kind = KindOther
			ge.Stderr = "cancelled"
		case opts.Transfer:
			// Still making progress after hours: not a host being down.
			ge.Kind = KindOther
			ge.Stderr = fmt.Sprintf("still running after %s; stopped", limit)
		default:
			ge.Kind = KindNetwork
			ge.Stderr = fmt.Sprintf("timed out after %s", limit)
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
