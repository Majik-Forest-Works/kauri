// Package agent installs, removes and inspects Kauri's launchd job: a per-user
// LaunchAgent that runs `kauri sync --scheduled` on an interval.
package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/fileutil"
)

// Label is the launchd job's label.
const Label = "com.majikforestworks.kauri"

// CheckEvery is how often launchd starts the job. Each run syncs only if a
// sync is due, so the sync interval can be anything, and a sync missed while
// the Mac slept happens soon after it wakes. (launchd skips StartInterval
// firings that fall during sleep rather than catching up.)
const CheckEvery = 5 * time.Minute

// Launchctl is the part of launchctl that Kauri uses. Tests replace it.
type Launchctl interface {
	// Bootstrap loads the job from a plist file.
	Bootstrap(ctx context.Context, plist string) error
	// Bootout unloads the job with the given label.
	Bootout(ctx context.Context, label string) error
	// Print describes the loaded job, or returns ErrNotLoaded.
	Print(ctx context.Context, label string) (string, error)
}

// ErrNotLoaded is returned by Launchctl.Print when launchd does not know the job.
var ErrNotLoaded = errors.New("launchd job is not loaded")

// Manager manages the job's plist file and its registration with launchd.
type Manager struct {
	Label     string
	PlistPath string
	Launchctl Launchctl
}

// NewManager returns a Manager for the real launchd, with the plist in
// ~/Library/LaunchAgents.
func NewManager() (*Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return &Manager{
		Label:     Label,
		PlistPath: filepath.Join(home, "Library", "LaunchAgents", Label+".plist"),
		Launchctl: SystemLaunchctl{},
	}, nil
}

// Install writes the plist and (re)loads the job. Loading it runs a sync
// straight away, because the job has RunAtLoad set.
func (m *Manager) Install(ctx context.Context, spec Spec) error {
	spec.Label = m.Label
	data, err := Plist(spec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(spec.LogFile), 0o700); err != nil {
		return err
	}
	if err := m.unload(ctx); err != nil {
		return err
	}
	if err := fileutil.WriteAtomic(m.PlistPath, data, 0o644); err != nil {
		return err
	}

	// launchd finishes a bootout asynchronously, so an immediate bootstrap can
	// fail with an I/O error. Retry for a little while.
	var lastErr error
	for range 10 {
		if lastErr = m.Launchctl.Bootstrap(ctx, m.PlistPath); lastErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("could not load the launchd job: %w", lastErr)
}

// Uninstall unloads the job and removes its plist. It is not an error if the
// job was not installed.
func (m *Manager) Uninstall(ctx context.Context) error {
	if err := m.unload(ctx); err != nil {
		return err
	}
	if err := os.Remove(m.PlistPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (m *Manager) unload(ctx context.Context) error {
	if _, err := m.Launchctl.Print(ctx, m.Label); errors.Is(err, ErrNotLoaded) {
		return nil
	}
	if err := m.Launchctl.Bootout(ctx, m.Label); err != nil {
		return fmt.Errorf("could not unload the launchd job: %w", err)
	}
	return nil
}

// Status is the job's state.
type Status struct {
	PlistPath    string
	Installed    bool      // the plist exists
	Plist        Installed // what the plist says, when Installed
	PlistErr     error     // set when the plist exists but cannot be read
	Loaded       bool      // launchd knows the job
	Running      bool      // a sync started by launchd is running now
	Runs         int       // runs since the job was loaded
	LastExitCode string    // as launchd reports it, e.g. "0" or "(never exited)"
}

// Status inspects the plist and asks launchd about the job.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	st := Status{PlistPath: m.PlistPath}
	data, err := os.ReadFile(m.PlistPath)
	switch {
	case err == nil:
		st.Installed = true
		st.Plist, st.PlistErr = ParsePlist(data)
	case !errors.Is(err, fs.ErrNotExist):
		return st, err
	}

	out, err := m.Launchctl.Print(ctx, m.Label)
	if errors.Is(err, ErrNotLoaded) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Loaded = true
	fields := parsePrint(out)
	st.Running = fields["state"] == "running"
	fmt.Sscan(fields["runs"], &st.Runs)
	st.LastExitCode = fields["last exit code"]
	return st, nil
}

var printField = regexp.MustCompile(`^\t([a-z][a-z ]*) = (.*)$`)

// parsePrint picks the top-level "name = value" lines out of launchctl print.
func parsePrint(out string) map[string]string {
	fields := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if m := printField.FindStringSubmatch(line); m != nil {
			if _, seen := fields[m[1]]; !seen {
				fields[m[1]] = strings.TrimSpace(m[2])
			}
		}
	}
	return fields
}

// SystemLaunchctl runs /bin/launchctl in the user's GUI domain.
type SystemLaunchctl struct{}

func domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func (SystemLaunchctl) run(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return string(out), fmt.Errorf("launchctl %s: %s", args[0], msg)
	}
	return string(out), nil
}

func (l SystemLaunchctl) Bootstrap(ctx context.Context, plist string) error {
	_, err := l.run(ctx, "bootstrap", domain(), plist)
	return err
}

func (l SystemLaunchctl) Bootout(ctx context.Context, label string) error {
	_, err := l.run(ctx, "bootout", domain()+"/"+label)
	return err
}

func (l SystemLaunchctl) Print(ctx context.Context, label string) (string, error) {
	cmd := exec.CommandContext(ctx, "/bin/launchctl", "print", domain()+"/"+label)
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		// launchctl print exits non-zero ("Could not find service") when the job
		// is not loaded.
		if errors.As(err, &exit) && strings.Contains(string(out), "find service") {
			return "", ErrNotLoaded
		}
		return "", fmt.Errorf("launchctl print: %s", strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// ResolveProgram returns the path the job should run kauri from: the running
// binary, or for a Homebrew install the stable bin/ symlink rather than the
// versioned Cellar path, so upgrades don't break the job.
func ResolveProgram() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return programFor(exe)
}

func programFor(exe string) (string, error) {
	if strings.Contains(exe, "/go-build") {
		return "", errors.New("kauri is running from a temporary `go run` build; install it first (go install or Homebrew)")
	}
	if i := strings.Index(exe, "/Cellar/"); i >= 0 {
		link := filepath.Join(exe[:i], "bin", filepath.Base(exe))
		if _, err := os.Stat(link); err == nil {
			return link, nil
		}
	}
	return exe, nil
}

// SearchPath builds the job's PATH. launchd's default PATH is minimal, so the
// directories of the git and ssh found in the current PATH come first, so the
// job uses the same ones as the user's shell (e.g. Homebrew's git).
func SearchPath() string {
	var dirs []string
	for _, tool := range []string{"git", "ssh"} {
		if p, err := exec.LookPath(tool); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				dirs = append(dirs, filepath.Dir(abs))
			}
		}
	}
	dirs = append(dirs, "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	var out []string
	for _, d := range dirs {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return strings.Join(out, ":")
}
