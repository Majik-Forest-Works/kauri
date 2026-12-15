// Package tui is Kauri's interactive terminal view. It is a view over package
// core and contains no sync logic of its own.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
	"github.com/Majik-Forest-Works/kauri/internal/syncer"
)

// refreshEvery is how often the state file is re-read, so that a scheduled
// sync running in the background shows up live.
const refreshEvery = time.Second

// agentEvery is how many refreshes pass between asks to launchd.
const agentEvery = 5

// usageEvery is how many refreshes pass between disk usage measurements. Usage
// is also measured after anything that changes the mirrors.
const usageEvery = 60

// Run shows the TUI until the user quits.
func Run(ctx context.Context, svc *core.Service, version string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	m := newModel(ctx, svc, version, self)
	_, err = tea.NewProgram(m, tea.WithContext(ctx)).Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil // interrupted from outside, e.g. Ctrl-C delivered as a signal
	}
	return err
}

type mode int

const (
	modeList mode = iota
	modeDetails
	modeConfirmRemove
	modeAdd
	modeSettings
	modeEditSetting
	modeLog
	modeConfirmUninstall
)

type model struct {
	ctx     context.Context
	svc     *core.Service
	version string
	self    string // the kauri binary, run for `kauri add`

	width, height int

	env     *core.Env
	report  core.Report
	loadErr error
	agent   core.AgentState
	usage   core.Usage
	usageOK bool
	ticks   int

	mode    mode
	cursor  int
	setting int // selected row in the settings screen

	flash    string
	flashErr bool

	syncing    bool // a sync started by this TUI is running
	syncCancel context.CancelFunc
	quitting   bool

	input   textinput.Model
	inputOK string // validation error shown under the input
	logView viewport.Model
}

func newModel(ctx context.Context, svc *core.Service, version, self string) *model {
	in := textinput.New()
	in.CharLimit = 500
	return &model{
		ctx: ctx, svc: svc, version: version, self: self,
		width: 100, height: 30,
		input:   in,
		logView: viewport.New(),
	}
}

// Messages.
type (
	tickMsg      time.Time
	refreshedMsg struct {
		env    *core.Env
		report core.Report
		err    error
	}
	agentMsg struct {
		state core.AgentState
		err   error
	}
	usageMsg struct {
		usage core.Usage
		err   error
	}
	syncDoneMsg struct {
		results []syncer.Result
		err     error
	}
	addDoneMsg struct{ err error }
	// opDoneMsg ends an operation that only needs a message and a refresh.
	opDoneMsg struct {
		msg string
		err error
	}
)

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.refresh(), m.refreshAgent(), m.measureUsage(), tick())
}

func (m *model) measureUsage() tea.Cmd {
	svc := m.svc
	return func() tea.Msg {
		env, err := svc.Load()
		if err != nil {
			return usageMsg{err: err}
		}
		u, err := svc.Usage(env)
		return usageMsg{usage: u, err: err}
	}
}

func (m *model) refresh() tea.Cmd {
	svc := m.svc
	return func() tea.Msg {
		env, err := svc.Load()
		if err != nil {
			return refreshedMsg{err: err}
		}
		rep, err := svc.Status(env)
		return refreshedMsg{env: env, report: rep, err: err}
	}
}

func (m *model) refreshAgent() tea.Cmd {
	svc, ctx, env := m.svc, m.ctx, m.env
	return func() tea.Msg {
		if env == nil {
			var err error
			if env, err = svc.Load(); err != nil {
				return agentMsg{err: err}
			}
		}
		st, err := svc.AgentStatus(ctx, env)
		return agentMsg{state: st, err: err}
	}
}

func (m *model) setFlash(msg string, isErr bool) {
	m.flash, m.flashErr = msg, isErr
}

func (m *model) selected() (core.RepoStatus, bool) {
	if m.cursor < 0 || m.cursor >= len(m.report.Repos) {
		return core.RepoStatus{}, false
	}
	return m.report.Repos[m.cursor], true
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.sizeLog()
		return m, nil

	case tickMsg:
		m.ticks++
		cmds := []tea.Cmd{m.refresh(), tick()}
		if m.ticks%agentEvery == 0 {
			cmds = append(cmds, m.refreshAgent())
		}
		if m.ticks%usageEvery == 0 {
			cmds = append(cmds, m.measureUsage())
		}
		return m, tea.Batch(cmds...)

	case refreshedMsg:
		m.loadErr = msg.err
		if msg.err == nil {
			m.env, m.report = msg.env, msg.report
			m.cursor = min(m.cursor, max(len(m.report.Repos)-1, 0))
		}
		return m, nil

	case agentMsg:
		if msg.err == nil {
			m.agent = msg.state
		}
		return m, nil

	case usageMsg:
		if msg.err == nil {
			m.usage, m.usageOK = msg.usage, true
		}
		return m, nil

	case syncDoneMsg:
		m.syncing, m.syncCancel = false, nil
		if m.quitting {
			return m, tea.Quit
		}
		m.flashSyncResult(msg)
		return m, tea.Batch(m.refresh(), m.measureUsage())

	case addDoneMsg:
		if msg.err == nil {
			m.setFlash("Repository added.", false)
		} else {
			m.setFlash("The repository was not added.", true)
		}
		return m, tea.Batch(m.refresh(), m.refreshAgent(), m.measureUsage())

	case opDoneMsg:
		if msg.err != nil {
			m.setFlash(msg.err.Error(), true)
		} else {
			m.setFlash(msg.msg, false)
		}
		return m, tea.Batch(m.refresh(), m.refreshAgent(), m.measureUsage())

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m.quit()
		}
		return m.handleKey(msg)
	}

	// Anything else (cursor blink and the like) goes to the focused input.
	if m.mode == modeAdd || m.mode == modeEditSetting {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *model) flashSyncResult(msg syncDoneMsg) {
	switch {
	case errors.Is(msg.err, core.ErrSyncRunning):
		m.setFlash("A sync is already running.", true)
	case msg.err != nil:
		m.setFlash(msg.err.Error(), true)
	default:
		failed := 0
		for _, r := range msg.results {
			if r.Status != state.StatusOK {
				failed++
			}
		}
		switch {
		case len(msg.results) == 0:
			m.setFlash("Sync stopped.", true)
		case failed > 0:
			m.setFlash(fmt.Sprintf("%d of %d repositories could not be synced. Press enter on one for details.", failed, len(msg.results)), true)
		case len(msg.results) == 1:
			m.setFlash(fmt.Sprintf("Synced %s.", msg.results[0].Repo.Key()), false)
		default:
			m.setFlash(fmt.Sprintf("Synced %d repositories.", len(msg.results)), false)
		}
	}
}

func (m *model) quit() (tea.Model, tea.Cmd) {
	if m.syncing {
		// Stop git cleanly and quit once the sync has wound down.
		m.quitting = true
		m.syncCancel()
		m.setFlash("Stopping the sync…", false)
		return m, nil
	}
	return m, tea.Quit
}

func (m *model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch m.mode {
	case modeList:
		return m.listKey(key)
	case modeDetails:
		if key == "esc" || key == "enter" || key == "q" {
			m.mode = modeList
		}
		return m, nil
	case modeConfirmRemove:
		return m.confirmRemoveKey(key)
	case modeConfirmUninstall:
		if key == "y" {
			m.mode = modeList
			return m, m.uninstallAgent()
		}
		if key == "n" || key == "esc" {
			m.mode = modeList
		}
		return m, nil
	case modeAdd, modeEditSetting:
		return m.inputKey(msg)
	case modeSettings:
		return m.settingsKey(key)
	case modeLog:
		if key == "esc" || key == "q" || key == "l" {
			m.mode = modeList
			return m, nil
		}
		var cmd tea.Cmd
		m.logView, cmd = m.logView.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *model) listKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q":
		return m.quit()
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, max(len(m.report.Repos)-1, 0))
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = max(len(m.report.Repos)-1, 0)
	case "s":
		if r, ok := m.selected(); ok {
			rp, err := m.env.Find(r.Key)
			if err != nil {
				m.setFlash(err.Error(), true)
				return m, nil
			}
			return m, m.startSync([]repo.Repo{rp})
		}
	case "S":
		if m.env != nil && len(m.env.Repos) > 0 {
			return m, m.startSync(nil)
		}
	case "a":
		m.mode = modeAdd
		m.inputOK = ""
		m.input.Reset()
		m.input.Placeholder = "git@github.com:owner/repo.git"
		m.input.Prompt = "URL: "
		m.input.SetWidth(max(m.width-10, 20))
		return m, m.input.Focus()
	case "d":
		if _, ok := m.selected(); ok {
			m.mode = modeConfirmRemove
		}
	case "enter":
		if _, ok := m.selected(); ok {
			m.mode = modeDetails
		}
	case "l":
		m.mode = modeLog
		m.loadLog()
	case "c":
		if m.env != nil {
			m.mode = modeSettings
		}
	case "i":
		if m.agent.Installed || m.agent.Loaded {
			m.mode = modeConfirmUninstall
			return m, nil
		}
		return m, m.installAgent()
	case "r":
		return m, tea.Batch(m.refresh(), m.refreshAgent())
	case "esc":
		m.flash = ""
	}
	return m, nil
}

func (m *model) startSync(repos []repo.Repo) tea.Cmd {
	if m.syncing || m.report.SyncRunning {
		m.setFlash("A sync is already running.", true)
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.syncing, m.syncCancel = true, cancel
	m.setFlash("Syncing…", false)
	svc, env := m.svc, m.env
	return func() tea.Msg {
		defer cancel()
		results, err := svc.Sync(ctx, env, repos, syncer.RunOptions{})
		return syncDoneMsg{results: results, err: err}
	}
}

func (m *model) confirmRemoveKey(key string) (tea.Model, tea.Cmd) {
	r, ok := m.selected()
	if !ok || key == "esc" || key == "n" {
		m.mode = modeList
		return m, nil
	}
	var del bool
	switch key {
	case "k":
	case "D":
		del = true
	default:
		return m, nil
	}
	m.mode = modeList
	svc, ctx, env := m.svc, m.ctx, m.env
	return m, func() tea.Msg {
		rp, err := env.Find(r.Key)
		if err != nil {
			return opDoneMsg{err: err}
		}
		if err := svc.Remove(ctx, env, rp, del); err != nil {
			return opDoneMsg{err: err}
		}
		if del {
			return opDoneMsg{msg: fmt.Sprintf("Removed %s and deleted its mirror.", rp.Key())}
		}
		return opDoneMsg{msg: fmt.Sprintf("Removed %s. Its mirror is still at %s.", rp.Key(), r.Path)}
	}
}

func (m *model) inputKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.input.Blur()
		if m.mode == modeEditSetting {
			m.mode = modeSettings
		} else {
			m.mode = modeList
		}
		return m, nil
	case "enter":
		value := strings.TrimSpace(m.input.Value())
		if m.mode == modeAdd {
			return m.submitAdd(value)
		}
		return m.submitSetting(value)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *model) submitAdd(url string) (tea.Model, tea.Cmd) {
	r, err := repo.Parse(url)
	if err != nil {
		m.inputOK = err.Error()
		return m, nil
	}
	if m.env != nil {
		if existing, err := repo.Find(m.env.Repos, r.Key()); err == nil && strings.EqualFold(existing.Key(), r.Key()) {
			m.inputOK = existing.Key() + " is already added"
			return m, nil
		}
	}
	m.input.Blur()
	m.mode = modeList
	// The clone runs in the terminal, so ssh can ask about an unknown host key
	// and git can show its progress, exactly as `kauri add` on the command line.
	c := exec.Command(m.self, "add", "--wait", r.URL)
	c.Env = append(os.Environ(), "KAURI_CONFIG_DIR="+m.svc.ConfigDir, "KAURI_LOG_DIR="+m.svc.LogDir)
	return m, tea.ExecProcess(c, func(err error) tea.Msg { return addDoneMsg{err: err} })
}

func (m *model) settingsKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc", "q", "c":
		m.mode = modeList
	case "up", "k":
		m.setting = max(m.setting-1, 0)
	case "down", "j":
		m.setting = min(m.setting+1, len(config.Keys)-1)
	case "enter", "e":
		name := config.Keys[m.setting]
		value, _ := m.env.Config.Get(name)
		m.mode = modeEditSetting
		m.inputOK = ""
		m.input.Reset()
		m.input.Placeholder = ""
		m.input.Prompt = name + " = "
		m.input.SetValue(value)
		m.input.CursorEnd()
		m.input.SetWidth(max(m.width-len(name)-10, 20))
		return m, m.input.Focus()
	}
	return m, nil
}

func (m *model) submitSetting(value string) (tea.Model, tea.Cmd) {
	name := config.Keys[m.setting]
	// Validate first so a mistake can be corrected without leaving the input.
	if m.env != nil {
		probe := *m.env.Config
		if err := probe.Set(name, value); err != nil {
			m.inputOK = err.Error()
			return m, nil
		}
	}
	m.input.Blur()
	m.mode = modeSettings
	svc, ctx := m.svc, m.ctx
	return m, func() tea.Msg {
		res, err := svc.Set(ctx, name, value)
		if err != nil {
			return opDoneMsg{err: err}
		}
		msg := fmt.Sprintf("%s = %s", name, res.Value)
		if res.AgentUpdated {
			msg += fmt.Sprintf(". The launchd job now runs every %s.", config.FormatDuration(res.AgentEvery))
		}
		if res.RootMoved {
			msg += fmt.Sprintf(". Mirrors in %s were not moved; the next sync clones them again unless you move them.", res.OldRoot)
		}
		return opDoneMsg{msg: msg}
	}
}

func (m *model) installAgent() tea.Cmd {
	svc, ctx := m.svc, m.ctx
	return func() tea.Msg {
		env, err := svc.Load()
		if err != nil {
			return opDoneMsg{err: err}
		}
		spec, err := svc.InstallAgent(ctx, env)
		if err != nil {
			return opDoneMsg{err: err}
		}
		return opDoneMsg{msg: fmt.Sprintf("Installed the launchd job. It syncs every %s and at login, and is starting a sync now.",
			config.FormatDuration(spec.Every))}
	}
}

func (m *model) uninstallAgent() tea.Cmd {
	svc, ctx := m.svc, m.ctx
	return func() tea.Msg {
		if _, err := svc.UninstallAgent(ctx); err != nil {
			return opDoneMsg{err: err}
		}
		return opDoneMsg{msg: "Removed the launchd job. Mirrors and settings are kept."}
	}
}

// loadLog shows the end of kauri.log.
func (m *model) loadLog() {
	m.sizeLog()
	data, err := os.ReadFile(m.svc.LogPath())
	switch {
	case errors.Is(err, os.ErrNotExist):
		m.logView.SetContent("The log is empty: nothing has been synced yet.")
	case err != nil:
		m.logView.SetContent("Could not read the log: " + err.Error())
	default:
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) > 500 {
			lines = lines[len(lines)-500:]
		}
		m.logView.SetContent(strings.Join(lines, "\n"))
		m.logView.GotoBottom()
	}
}

func (m *model) sizeLog() {
	m.logView.SetWidth(max(m.width, 20))
	m.logView.SetHeight(max(m.height-6, 5)) // title, blank line and the framed key bar
}
