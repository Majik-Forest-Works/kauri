package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/agent"
	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/lock"
)

type harness struct {
	t       *testing.T
	dir     string
	root    string
	confDir string
	logDir  string
	program string
	launchd *fakeLaunchctl
	agent   *agent.Manager
}

// fakeLaunchctl stands in for launchd so tests never touch the real one.
type fakeLaunchctl struct{ loaded map[string]bool }

func (f *fakeLaunchctl) Bootstrap(_ context.Context, plist string) error {
	f.loaded[agent.Label] = true
	return nil
}

func (f *fakeLaunchctl) Bootout(_ context.Context, label string) error {
	delete(f.loaded, label)
	return nil
}

func (f *fakeLaunchctl) Print(_ context.Context, label string) (string, error) {
	if !f.loaded[label] {
		return "", agent.ErrNotLoaded
	}
	return "\tstate = not running\n\truns = 1\n\tlast exit code = 0\n", nil
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	global := filepath.Join(dir, "gitconfig")
	os.WriteFile(global, []byte("[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH_COMMAND", "ssh")
	h := &harness{
		t: t, dir: dir,
		root:    filepath.Join(dir, "mirrors"),
		confDir: filepath.Join(dir, "config"),
		logDir:  filepath.Join(dir, "logs"),
		program: filepath.Join(dir, "bin", "kauri"),
		launchd: &fakeLaunchctl{loaded: map[string]bool{}},
	}
	os.MkdirAll(filepath.Dir(h.program), 0o755)
	os.WriteFile(h.program, nil, 0o755)
	h.agent = &agent.Manager{
		Label:     agent.Label,
		PlistPath: filepath.Join(dir, "LaunchAgents", agent.Label+".plist"),
		Launchctl: h.launchd,
	}
	return h
}

// origin creates a bare repository with one commit and returns its file:// URL.
func (h *harness) origin(name string) (url, path string) {
	h.t.Helper()
	path = filepath.Join(h.dir, "origins", name+".git")
	work := filepath.Join(h.dir, "work-"+name)
	for _, args := range [][]string{
		{"init", "--bare", "-q", path},
		{"clone", "-q", path, work},
		{"-C", work, "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", work, "push", "-q", "origin", "main"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			h.t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return "file://" + path, path
}

// run runs kauri with args and returns its exit code and output.
func (h *harness) run(stdin string, args ...string) (int, string) {
	h.t.Helper()
	var out bytes.Buffer
	app := &App{
		ConfigDir:   h.confDir,
		Stdin:       strings.NewReader(stdin),
		Stdout:      &out,
		Stderr:      &out,
		Interactive: func() bool { return stdin != "" },
		LogDir:      h.logDir,
		Agent:       h.agent,
		Program:     func() (string, error) { return h.program, nil },
	}
	code := app.Execute(context.Background(), args)
	return code, out.String()
}

func (h *harness) mustRun(args ...string) string {
	h.t.Helper()
	code, out := h.run("", args...)
	if code != 0 {
		h.t.Fatalf("kauri %s: exit %d\n%s", strings.Join(args, " "), code, out)
	}
	return out
}

func TestWorkflow(t *testing.T) {
	h := newHarness(t)
	shopURL, shopOrigin := h.origin("shop")
	apiURL, _ := h.origin("api")

	if out := h.mustRun("list"); !strings.Contains(out, "No repositories yet") {
		t.Errorf("list on empty config: %s", out)
	}
	h.mustRun("config", "set", "root", h.root)
	if out := h.mustRun("config", "get", "root"); strings.TrimSpace(out) != h.root {
		t.Errorf("config get root = %q", out)
	}

	out := h.mustRun("add", shopURL)
	if !strings.Contains(out, "Added local/") || !strings.Contains(out, "default branch main") {
		t.Errorf("add output: %s", out)
	}
	h.mustRun("add", apiURL)
	if code, out := h.run("", "add", shopURL); code == 0 || !strings.Contains(out, "already added") {
		t.Errorf("duplicate add: exit %d: %s", code, out)
	}

	out = h.mustRun("list")
	if !strings.Contains(out, "origins/shop") || !strings.Contains(out, "origins/api") {
		t.Errorf("list: %s", out)
	}

	path := strings.TrimSpace(h.mustRun("path", "shop"))
	if _, err := os.Stat(filepath.Join(path, "HEAD")); err != nil {
		t.Errorf("mirror not at %s: %v", path, err)
	}

	out = h.mustRun("sync")
	if strings.Count(out, "✓") != 2 {
		t.Errorf("sync output: %s", out)
	}
	h.mustRun("sync", "api")

	out = h.mustRun("status")
	if !strings.Contains(out, "ok") || !strings.Contains(out, "main") {
		t.Errorf("status: %s", out)
	}

	// Breaking one origin makes sync and status fail, and status explain why.
	os.RemoveAll(shopOrigin)
	if code, out := h.run("", "sync"); code != 1 || !strings.Contains(out, "✗") {
		t.Errorf("sync with broken origin: exit %d: %s", code, out)
	}
	code, out := h.run("", "status", "--json")
	if code != 1 {
		t.Errorf("status exit = %d", code)
	}
	var report core.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("status --json: %v\n%s", err, out)
	}
	if report.Healthy || len(report.Repos) != 2 {
		t.Errorf("report = %+v", report)
	}
	for _, r := range report.Repos {
		if strings.HasSuffix(r.Key, "shop") && (r.Status != "failing" || r.LastError == "") {
			t.Errorf("shop in report = %+v", r)
		}
	}

	// Remove without --delete keeps the files.
	out = h.mustRun("remove", "shop")
	if !strings.Contains(out, "still at") {
		t.Errorf("remove output: %s", out)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("remove without --delete deleted the mirror")
	}

	// Remove with --delete asks first, unless --yes.
	apiPath := strings.TrimSpace(h.mustRun("path", "api"))
	if code, out := h.run("", "remove", "api", "--delete"); code == 0 || !strings.Contains(out, "--yes") {
		t.Errorf("non-interactive delete without --yes: exit %d: %s", code, out)
	}
	if code, out := h.run("n\n", "remove", "api", "--delete"); code != 0 || !strings.Contains(out, "Nothing removed") {
		t.Errorf("declined delete: exit %d: %s", code, out)
	}
	if code, out := h.run("y\n", "remove", "api", "--delete"); code != 0 || !strings.Contains(out, "Deleted") {
		t.Errorf("confirmed delete: exit %d: %s", code, out)
	}
	if _, err := os.Stat(apiPath); !os.IsNotExist(err) {
		t.Error("mirror still exists after --delete")
	}

	if out := h.mustRun("status"); !strings.Contains(out, "No repositories yet") {
		t.Errorf("status after removing everything: %s", out)
	}
}

func TestAddFailureDoesNotAddRepo(t *testing.T) {
	h := newHarness(t)
	h.mustRun("config", "set", "root", h.root)
	code, out := h.run("", "add", "file://"+filepath.Join(h.dir, "missing.git"))
	if code == 0 || !strings.Contains(out, "could not clone") || !strings.Contains(out, "Check the URL") {
		t.Errorf("add of missing repo: exit %d: %s", code, out)
	}
	if out := h.mustRun("list"); !strings.Contains(out, "No repositories yet") {
		t.Errorf("failed add left a repo in the config: %s", out)
	}
}

func TestSyncWhileLocked(t *testing.T) {
	h := newHarness(t)
	url, _ := h.origin("shop")
	h.mustRun("config", "set", "root", h.root)
	h.mustRun("add", url)

	l, err := lock.TryAcquire(filepath.Join(h.confDir, SyncLockName))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()

	if code, out := h.run("", "sync"); code != 1 || !strings.Contains(out, "already running") {
		t.Errorf("manual sync while locked: exit %d: %s", code, out)
	}
	if code, out := h.run("", "sync", "--scheduled"); code != 0 || out != "" {
		t.Errorf("scheduled sync while locked: exit %d: %q", code, out)
	}
	if code, out := h.run("", "remove", "shop", "--delete", "--yes"); code == 0 || !strings.Contains(out, "sync is already running") {
		t.Errorf("delete while locked: exit %d: %s", code, out)
	}
}

func TestConfigErrors(t *testing.T) {
	h := newHarness(t)
	if code, out := h.run("", "config", "set", "interval", "1m"); code == 0 || !strings.Contains(out, "at least 5m") {
		t.Errorf("bad interval: exit %d: %s", code, out)
	}
	if code, out := h.run("", "config", "set", "colour", "green"); code == 0 || !strings.Contains(out, "unknown setting") {
		t.Errorf("unknown key: exit %d: %s", code, out)
	}
	if code, _ := h.run("", "path", "nothing"); code == 0 {
		t.Error("path of unknown repo succeeded")
	}
}

func TestAgentLifecycle(t *testing.T) {
	h := newHarness(t)

	if code, out := h.run("", "agent", "status"); code != 1 || !strings.Contains(out, "not installed") {
		t.Errorf("status before install: exit %d: %s", code, out)
	}

	out := h.mustRun("agent", "install")
	if !strings.Contains(out, "every 1h") || !strings.Contains(out, "no repositories yet") {
		t.Errorf("install output: %s", out)
	}
	if !h.launchd.loaded[agent.Label] {
		t.Fatal("job not loaded")
	}
	plist := func() agent.Installed {
		data, err := os.ReadFile(h.agent.PlistPath)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := agent.ParsePlist(data)
		if err != nil {
			t.Fatal(err)
		}
		return inst
	}
	inst := plist()
	if inst.Program != h.program || strings.Join(inst.Args, " ") != "sync --scheduled" ||
		inst.Env["KAURI_CONFIG_DIR"] != h.confDir || inst.Env["KAURI_LOG_DIR"] != h.logDir || !strings.Contains(inst.Env["PATH"], "/usr/bin") {
		t.Errorf("plist = %+v", inst)
	}

	if out := h.mustRun("agent", "status"); !regexp.MustCompile(`Loaded:\s+yes`).MatchString(out) {
		t.Errorf("status after install: %s", out)
	}

	// Changing the interval rewrites and reloads the job.
	out = h.mustRun("config", "set", "interval", "30m")
	if !strings.Contains(out, "Updated the launchd job to run every 30m") {
		t.Errorf("config set interval: %s", out)
	}
	if plist().Every != 30*time.Minute {
		t.Errorf("interval in plist = %v", plist().Every)
	}

	// A job that disagrees with the config is reported.
	h.mustRun("agent", "install")
	cfg := filepath.Join(h.confDir, "config.toml")
	data, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.Replace(string(data), `interval = "30m"`, `interval = "2h"`, 1)), 0o644)
	if code, out := h.run("", "agent", "status"); code != 1 || !strings.Contains(out, "config says 2h") {
		t.Errorf("status with stale interval: exit %d: %s", code, out)
	}

	// A job pointing at a binary that is gone is reported.
	os.Remove(h.program)
	if code, out := h.run("", "agent", "status"); code != 1 || !strings.Contains(out, "no longer exists") {
		t.Errorf("status with missing program: exit %d: %s", code, out)
	}

	if out := h.mustRun("agent", "uninstall"); !strings.Contains(out, "Removed") {
		t.Errorf("uninstall: %s", out)
	}
	if _, err := os.Stat(h.agent.PlistPath); !os.IsNotExist(err) {
		t.Error("plist still exists")
	}
	if h.launchd.loaded[agent.Label] {
		t.Error("job still loaded")
	}
	if out := h.mustRun("agent", "uninstall"); !strings.Contains(out, "not installed") {
		t.Errorf("second uninstall: %s", out)
	}
}

func TestConfigSetIntervalWithoutAgent(t *testing.T) {
	h := newHarness(t)
	out := h.mustRun("config", "set", "interval", "2h")
	if strings.Contains(out, "launchd") {
		t.Errorf("interval change touched the job although none is installed: %s", out)
	}
	if _, err := os.Stat(h.agent.PlistPath); !os.IsNotExist(err) {
		t.Error("plist created")
	}
}

func TestLogging(t *testing.T) {
	h := newHarness(t)
	url, _ := h.origin("shop")
	h.mustRun("status")
	h.mustRun("list")
	h.mustRun("config", "get")
	if _, err := os.Stat(h.logDir); !os.IsNotExist(err) {
		t.Error("a read-only command created the log")
	}
	h.mustRun("config", "set", "root", h.root)

	h.mustRun("add", url)
	h.mustRun("sync")
	h.run("", "sync", "nothing")
	h.mustRun("remove", "shop")

	data, err := os.ReadFile(filepath.Join(h.logDir, "kauri.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"setting changed", "repo added", "sync started", "repo synced", "sync finished", "repo removed"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("log lacks %q:\n%s", want, data)
		}
	}
}
