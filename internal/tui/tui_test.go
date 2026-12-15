package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Majik-Forest-Works/kauri/internal/agent"
	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/lock"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
)

type fakeLaunchctl struct{ loaded bool }

func (f *fakeLaunchctl) Bootstrap(context.Context, string) error { f.loaded = true; return nil }
func (f *fakeLaunchctl) Bootout(context.Context, string) error   { f.loaded = false; return nil }
func (f *fakeLaunchctl) Print(context.Context, string) (string, error) {
	if !f.loaded {
		return "", agent.ErrNotLoaded
	}
	return "\tstate = not running\n\truns = 1\n\tlast exit code = 0\n", nil
}

type fixture struct {
	t       *testing.T
	dir     string
	svc     *core.Service
	launchd *fakeLaunchctl
	m       *model
}

func newFixture(t *testing.T, origins ...string) *fixture {
	t.Helper()
	dir := t.TempDir()
	global := filepath.Join(dir, "gitconfig")
	os.WriteFile(global, []byte("[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH_COMMAND", "ssh")

	program := filepath.Join(dir, "bin", "kauri")
	os.MkdirAll(filepath.Dir(program), 0o755)
	os.WriteFile(program, nil, 0o755)
	f := &fixture{t: t, dir: dir, launchd: &fakeLaunchctl{}}
	f.svc = &core.Service{
		ConfigDir: filepath.Join(dir, "config"),
		LogDir:    filepath.Join(dir, "logs"),
		Agent: &agent.Manager{
			Label:     agent.Label,
			PlistPath: filepath.Join(dir, "LaunchAgents", agent.Label+".plist"),
			Launchctl: f.launchd,
		},
		Program: func() (string, error) { return program, nil },
	}
	if _, err := f.svc.Set(context.Background(), "root", filepath.Join(dir, "mirrors")); err != nil {
		t.Fatal(err)
	}
	for _, name := range origins {
		f.addOrigin(name)
	}
	f.m = newModel(context.Background(), f.svc, "test", program)
	f.m.width, f.m.height = 140, 30
	f.drain(f.m.refresh())
	f.drain(f.m.refreshAgent())
	f.drain(f.m.measureUsage())
	return f
}

// addOrigin creates an origin repository with one commit and adds it.
func (f *fixture) addOrigin(name string) {
	f.t.Helper()
	origin := filepath.Join(f.dir, "origins", name+".git")
	work := filepath.Join(f.dir, "work-"+name)
	for _, args := range [][]string{
		{"init", "--bare", "-q", origin},
		{"clone", "-q", origin, work},
		{"-C", work, "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", work, "push", "-q", "origin", "main"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			f.t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	r, err := repo.Parse("file://" + origin)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.svc.Add(context.Background(), r, false, nil); err != nil {
		f.t.Fatal(err)
	}
}

// press sends a key. Commands it returns are not run.
func (f *fixture) press(keys ...string) tea.Cmd {
	f.t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "up":
			msg = tea.KeyPressMsg{Code: tea.KeyUp}
		default:
			r := []rune(k)[0]
			msg = tea.KeyPressMsg{Code: r, Text: k}
		}
		_, cmd = f.m.Update(msg)
	}
	return cmd
}

// typeText types into the focused input.
func (f *fixture) typeText(s string) {
	for _, r := range s {
		f.m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// drain runs cmd and feeds the TUI's own messages back into the model,
// following up with the commands they return. Other messages (cursor blinks,
// ticks) are not ours to run in a test and are dropped.
func (f *fixture) drain(cmd tea.Cmd) {
	f.t.Helper()
	if cmd == nil {
		return
	}
	msg := cmd()
	switch msg := msg.(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			f.drain(c)
		}
	case refreshedMsg, agentMsg, usageMsg, syncDoneMsg, opDoneMsg, addDoneMsg:
		_, next := f.m.Update(msg)
		f.drain(next)
	}
}

var ansiCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

// view is the rendered screen as plain text, without colours and styles.
func (f *fixture) view() string { return ansiCodes.ReplaceAllString(f.m.View().Content, "") }

func (f *fixture) config() *config.Config {
	c, err := config.Load(f.svc.ConfigPath())
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func TestListShowsRepos(t *testing.T) {
	f := newFixture(t, "shop", "api")
	v := f.view()
	for _, want := range []string{"Kauri", "origins/shop", "origins/api", "ok", "main", "off · press i to turn on", "sync all"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if !f.m.View().AltScreen {
		t.Error("TUI does not use the alternate screen")
	}
}

func TestEmptyList(t *testing.T) {
	f := newFixture(t)
	if v := f.view(); !strings.Contains(v, "No repositories yet") {
		t.Errorf("view:\n%s", v)
	}
	f.press("s", "S", "d", "enter") // must not panic or change mode
	if f.m.mode != modeList {
		t.Errorf("mode = %v", f.m.mode)
	}
}

func TestNavigationAndDetails(t *testing.T) {
	f := newFixture(t, "shop", "api")
	f.press("down", "down", "down")
	if f.m.cursor != 1 {
		t.Errorf("cursor = %d after moving past the end", f.m.cursor)
	}
	f.press("k")
	if f.m.cursor != 0 {
		t.Errorf("cursor = %d", f.m.cursor)
	}

	f.press("enter")
	if f.m.mode != modeDetails {
		t.Fatalf("mode = %v", f.m.mode)
	}
	v := f.view()
	for _, want := range []string{"origins/shop", "file://", "Mirror", "git remote add kauri", "git clone"} {
		if !strings.Contains(v, want) {
			t.Errorf("details lack %q:\n%s", want, v)
		}
	}
	f.press("esc")
	if f.m.mode != modeList {
		t.Errorf("esc did not go back: %v", f.m.mode)
	}
}

func TestSync(t *testing.T) {
	f := newFixture(t, "shop", "api")
	f.drain(f.press("s"))
	if !strings.Contains(f.m.flash, "Synced local/") || f.m.flashErr {
		t.Errorf("flash after syncing one = %q", f.m.flash)
	}
	f.drain(f.press("S"))
	if f.m.flash != "Synced 2 repositories." {
		t.Errorf("flash after syncing all = %q", f.m.flash)
	}
	if f.m.syncing {
		t.Error("still marked as syncing")
	}

	// A sync running elsewhere (e.g. launchd) is shown and not doubled.
	l, err := lock.TryAcquire(f.svc.SyncLockPath())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	f.drain(f.m.refresh())
	if !strings.Contains(f.view(), "syncing now…") {
		t.Errorf("running sync not shown:\n%s", f.view())
	}
	if cmd := f.press("S"); cmd != nil || !strings.Contains(f.m.flash, "already running") {
		t.Errorf("second sync started: flash %q", f.m.flash)
	}
}

func TestSyncFailureIsReported(t *testing.T) {
	f := newFixture(t, "shop")
	os.RemoveAll(filepath.Join(f.dir, "origins", "shop.git"))
	f.drain(f.press("S"))
	if !f.m.flashErr || !strings.Contains(f.m.flash, "1 of 1") {
		t.Errorf("flash = %q", f.m.flash)
	}
	if v := f.view(); !strings.Contains(v, "failing") {
		t.Errorf("failing status not shown:\n%s", v)
	}
	f.press("enter")
	if v := f.view(); !strings.Contains(v, "Last error") || !strings.Contains(v, "Check the URL") {
		t.Errorf("details lack the error and hint:\n%s", v)
	}
}

func TestRemove(t *testing.T) {
	f := newFixture(t, "shop", "api")
	mirror := f.m.report.Repos[0].Path

	f.press("d")
	if f.m.mode != modeConfirmRemove || !strings.Contains(f.view(), "Remove local/") {
		t.Fatalf("no confirmation:\n%s", f.view())
	}
	f.press("esc")
	if len(f.config().Repo) != 2 {
		t.Error("esc removed the repository")
	}

	f.drain(f.press("d", "k"))
	if len(f.config().Repo) != 1 || len(f.m.report.Repos) != 1 {
		t.Errorf("repo not removed: %+v", f.config().Repo)
	}
	if _, err := os.Stat(mirror); err != nil {
		t.Error("k deleted the mirror")
	}

	mirror = f.m.report.Repos[0].Path
	f.drain(f.press("d", "D"))
	if len(f.config().Repo) != 0 {
		t.Error("repo not removed")
	}
	if _, err := os.Stat(mirror); !os.IsNotExist(err) {
		t.Error("D did not delete the mirror")
	}
}

func TestAdd(t *testing.T) {
	f := newFixture(t, "shop")
	f.press("a")
	if f.m.mode != modeAdd || !strings.Contains(f.view(), "Add a repository") {
		t.Fatalf("not in add mode:\n%s", f.view())
	}

	f.typeText("not a url")
	f.press("enter")
	if f.m.mode != modeAdd || f.m.inputOK == "" {
		t.Errorf("invalid URL accepted (mode %v)", f.m.mode)
	}

	f.m.input.SetValue("")
	f.typeText("file://" + filepath.Join(f.dir, "origins", "shop.git"))
	f.press("enter")
	if f.m.mode != modeAdd || !strings.Contains(f.m.inputOK, "already added") {
		t.Errorf("duplicate accepted: %q", f.m.inputOK)
	}

	f.m.input.SetValue("")
	f.typeText("git@github.com:acme/new.git")
	if cmd := f.press("enter"); cmd == nil || f.m.mode != modeList {
		t.Errorf("valid URL did not start kauri add (mode %v)", f.m.mode)
	}

	f.press("a", "esc")
	if f.m.mode != modeList {
		t.Errorf("esc did not cancel add")
	}
}

func TestSettings(t *testing.T) {
	f := newFixture(t, "shop")
	f.press("c")
	if f.m.mode != modeSettings || !strings.Contains(f.view(), "stale_after") {
		t.Fatalf("settings not shown:\n%s", f.view())
	}
	f.press("down", "enter") // interval
	if f.m.mode != modeEditSetting || f.m.input.Value() != "1h" {
		t.Fatalf("editing %q in mode %v", f.m.input.Value(), f.m.mode)
	}

	f.m.input.SetValue("")
	f.typeText("1m")
	f.press("enter")
	if f.m.mode != modeEditSetting || !strings.Contains(f.m.inputOK, "at least 5m") {
		t.Errorf("invalid interval accepted: %q", f.m.inputOK)
	}

	f.m.input.SetValue("")
	f.typeText("30m")
	f.drain(f.press("enter"))
	if f.m.mode != modeSettings || f.m.flash != "interval = 30m" {
		t.Errorf("mode %v, flash %q", f.m.mode, f.m.flash)
	}
	if time.Duration(f.config().Interval) != 30*time.Minute {
		t.Error("interval not saved")
	}
	f.press("esc")
	if f.m.mode != modeList {
		t.Errorf("esc did not leave settings")
	}
}

func TestScheduleToggle(t *testing.T) {
	f := newFixture(t, "shop")
	f.drain(f.press("i"))
	if !f.launchd.loaded || !strings.Contains(f.m.flash, "Installed the launchd job") {
		t.Fatalf("not installed: flash %q", f.m.flash)
	}
	if v := f.view(); !strings.Contains(v, "every 1h") || !strings.Contains(v, "turn off schedule") {
		t.Errorf("header does not show the schedule:\n%s", v)
	}

	// The next run is estimated from the last scheduled one.
	f.m.report.LastScheduled = time.Now().Add(-20 * time.Minute)
	if v := f.view(); !strings.Contains(v, "next in 40m") {
		t.Errorf("next run not shown:\n%s", v)
	}

	f.press("i")
	if f.m.mode != modeConfirmUninstall {
		t.Fatalf("no confirmation before turning off: %v", f.m.mode)
	}
	f.press("n")
	if !f.launchd.loaded {
		t.Error("n turned the schedule off")
	}
	f.drain(f.press("i", "y"))
	if f.launchd.loaded || !strings.Contains(f.view(), "off · press i to turn on") {
		t.Errorf("schedule still on:\n%s", f.view())
	}
}

func TestLogView(t *testing.T) {
	f := newFixture(t, "shop")
	f.press("l")
	if f.m.mode != modeLog || !strings.Contains(f.view(), "repo added") {
		t.Errorf("log view:\n%s", f.view())
	}
	f.press("esc")
	if f.m.mode != modeList {
		t.Error("esc did not leave the log")
	}
}

func TestQuitWaitsForSync(t *testing.T) {
	f := newFixture(t, "shop")
	cancelled := false
	f.m.syncing = true
	f.m.syncCancel = func() { cancelled = true }

	if _, cmd := f.m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"}); cmd != nil {
		t.Error("quit while syncing did not wait")
	}
	if !cancelled || !f.m.quitting {
		t.Error("sync not cancelled")
	}
	_, cmd := f.m.Update(syncDoneMsg{})
	if cmd == nil {
		t.Fatal("no quit after the sync stopped")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("expected tea.Quit")
	}
}

func TestStatusStyles(t *testing.T) {
	cases := map[state.Status]bool{state.StatusOK: true, state.StatusFailing: false}
	for st := range cases {
		v := state.View{Status: st}
		if statusStyle(v).Render("x") == "" {
			t.Errorf("no style for %s", st)
		}
	}
}

func TestNarrowTerminal(t *testing.T) {
	f := newFixture(t, "shop")
	f.m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	if v := f.view(); !strings.Contains(v, "…") || !strings.Contains(v, "/shop") {
		t.Errorf("long names not shortened from the left at width 40:\n%s", v)
	}
}

func TestTruncateLeft(t *testing.T) {
	for in, want := range map[string]string{
		"gitlab.client.com/team/sub/app": "…/team/sub/app",
		"github.com/a/b":                 "github.com/a/b",
	} {
		if got := truncateLeft(in, 14); got != want {
			t.Errorf("truncateLeft(%q) = %q, want %q", in, got, want)
		}
	}
}

// Wide characters take two terminal cells; widths are counted in cells.
func TestWidthsCountCells(t *testing.T) {
	if got := pad("日本語", 8); got != "日本語  " {
		t.Errorf("pad = %q", got)
	}
	if got := truncate("日本語のブランチ", 7); ansi.StringWidth(got) > 7 || !strings.HasSuffix(got, "…") {
		t.Errorf("truncate = %q (%d cells)", got, ansi.StringWidth(got))
	}
	if got := truncateLeft("host/チーム/アプリ", 9); ansi.StringWidth(got) > 9 || !strings.HasPrefix(got, "…") {
		t.Errorf("truncateLeft = %q (%d cells)", got, ansi.StringWidth(got))
	}
}

func TestHeaderAndInfoBlock(t *testing.T) {
	f := newFixture(t, "shop", "api")
	f.drain(f.press("S"))
	v := f.view()
	for _, want := range []string{
		"▄▟███▙▄",                                // the tree
		"Local mirrors of your git repositories", // tagline
		"Mirrors", "mirrors",                     // root folder
		"Disk", " used", " free",
		"Repos", "2 · 2 ok",
		"Schedule", "Last sync", "just now · manual",
		"Settings", "4 parallel · 10m timeout · stale after 24h",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("header lacks %q:\n%s", want, v)
		}
	}
	if !f.m.usageOK || f.m.usage.Total == 0 {
		t.Errorf("disk usage not measured: %+v", f.m.usage)
	}

	// The details screen shows the mirror's size.
	f.press("enter")
	if v := f.view(); !strings.Contains(v, "Size") {
		t.Errorf("details lack the size:\n%s", v)
	}
}

func TestTreeHiddenWhenSmall(t *testing.T) {
	f := newFixture(t, "shop")
	f.m.Update(tea.WindowSizeMsg{Width: 140, Height: 20})
	v := f.view()
	if strings.Contains(v, "▄▟███▙▄") {
		t.Errorf("tree shown in a short terminal:\n%s", v)
	}
	if !strings.Contains(v, "Disk") || !strings.Contains(v, "origins/shop") {
		t.Errorf("info block or list missing without the tree:\n%s", v)
	}
	if lines := strings.Count(v, "\n") + 1; lines > 20 {
		t.Errorf("view has %d lines in a 20-line terminal", lines)
	}
}

func TestKeyBarBetweenRules(t *testing.T) {
	f := newFixture(t, "shop")
	for _, keys := range [][]string{nil, {"enter"}, {"esc", "c"}, {"esc", "l"}} {
		f.press(keys...)
		lines := strings.Split(f.view(), "\n")
		var rules []int
		for i, l := range lines {
			if strings.HasPrefix(l, "────") {
				rules = append(rules, i)
			}
		}
		if len(rules) != 2 || rules[1] != len(lines)-1 || rules[1]-rules[0] < 2 {
			t.Errorf("after %v: rules at %v of %d lines:\n%s", keys, rules, len(lines), f.view())
		}
	}
}
