package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/core"
	"github.com/Majik-Forest-Works/kauri/internal/humanize"
	"github.com/Majik-Forest-Works/kauri/internal/state"
)

// Basic ANSI colours follow the user's terminal theme, light or dark. Brown
// has no basic ANSI colour, so the trunk uses a 256-colour brown.
var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("2"))
	crownStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	trunkStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("130"))
	dimStyle      = lipgloss.NewStyle().Faint(true)
	boldStyle     = lipgloss.NewStyle().Bold(true)
	headerStyle   = lipgloss.NewStyle().Bold(true).Faint(true)
	selectedStyle = lipgloss.NewStyle().Bold(true).Reverse(true)
	okStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	warnStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	busyStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	boxStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(0, 1)
)

// tree is a kauri: a broad crown of clumps on a tall, clean trunk. The first
// three lines are the crown.
var tree = []string{
	"   ▄▟███▙▄ ▄▟████▙▄",
	" ▄████████████████▙",
	"  ▀▀▀▀▜▙▀▀▜▛▀▀▟▛▀▀▀",
	"        ▝▚▖▐▌▗▞▘",
	"          ▐██▌",
	"          ▐██▌",
	"         ▄████▄",
}

const (
	treeWidth = 20
	crownRows = 3
	// Below this size the tree is left out to save room for the list.
	treeMinHeight = 24
	treeMinWidth  = 90
	// The info block uses two columns only if the right one gets this much room.
	minRightColumn = 40
)

func renderTree() string {
	lines := make([]string, len(tree))
	for i, l := range tree {
		style := trunkStyle
		if i < crownRows {
			style = crownStyle
		}
		lines[i] = style.Render(pad(l, treeWidth))
	}
	return strings.Join(lines, "\n")
}

func (m *model) View() tea.View {
	var s string
	switch m.mode {
	case modeDetails:
		s = m.detailsView()
	case modeSettings, modeEditSetting:
		s = m.settingsView()
	case modeLog:
		s = m.logScreen()
	default:
		s = m.listView()
	}
	v := tea.NewView(s)
	v.AltScreen = true
	v.WindowTitle = "Kauri"
	return v
}

func (m *model) now() time.Time { return m.svc.Now() }

// header is the tree, the title and the info block. On small terminals the
// tree is left out.
func (m *model) header() string {
	title := titleStyle.Render("Kauri") + " " + dimStyle.Render(m.version)
	tagline := dimStyle.Render("Local mirrors of your git repositories")

	withTree := m.height >= treeMinHeight && m.width >= treeMinWidth
	boxWidth := m.width
	if withTree {
		boxWidth = m.width - treeWidth - 1
	}
	info := m.infoBlock(boxWidth)

	if !withTree {
		return title + "  " + tagline + "\n" + info
	}
	right := lipgloss.JoinVertical(lipgloss.Left, title, tagline, info)
	return lipgloss.JoinHorizontal(lipgloss.Top, renderTree(), " ", right)
}

// infoBlock is the bordered summary: where mirrors live and how much space
// they take, the repositories' health, the schedule, the last sync and the
// settings that affect syncing.
func (m *model) infoBlock(width int) string {
	inner := max(width-4, 20) // border and padding

	type field struct {
		label, value string
		path         bool // shorten from the left, keeping the end
	}
	left := []field{
		{"Mirrors", m.rootText(), true},
		{"Disk", m.diskText(), false},
		{"Repos", m.reposText(), false},
	}
	right := []field{
		{"Schedule", m.scheduleText(), false},
		{"Last sync", m.lastSyncText(), false},
		{"Settings", m.settingsText(), false},
	}

	const labelW, colGap = 10, 3
	render := func(f field, w int) string {
		value := f.value
		if f.path {
			value = truncateLeft(value, w-labelW)
		}
		return dimStyle.Render(pad(f.label, labelW)) + fit(value, w-labelW)
	}

	// The right column gets the width its content needs; the left column gets
	// the rest, where the mirror path shortens to fit. If that leaves the left
	// column too narrow for its other values, the right column gives way.
	leftNeed, rightNeed := 0, 0
	for _, f := range left {
		if !f.path {
			leftNeed = max(leftNeed, labelW+lipgloss.Width(f.value))
		}
	}
	for _, f := range right {
		rightNeed = max(rightNeed, labelW+lipgloss.Width(f.value))
	}
	rightW := min(rightNeed, inner-colGap-leftNeed)
	leftW := inner - colGap - rightW

	var rows []string
	if rightW >= minRightColumn {
		for i := range left {
			rows = append(rows, render(left[i], leftW)+strings.Repeat(" ", colGap)+render(right[i], rightW))
		}
	} else {
		for _, f := range append(left, right...) {
			rows = append(rows, render(f, inner))
		}
	}
	return boxStyle.Width(width).Render(strings.Join(rows, "\n"))
}

// fit pads or shortens styled text to exactly w columns.
func fit(s string, w int) string {
	if lipgloss.Width(s) > w {
		return lipgloss.NewStyle().MaxWidth(w).Render(s)
	}
	return s + strings.Repeat(" ", w-lipgloss.Width(s))
}

func (m *model) rootText() string {
	if m.env == nil {
		return "-"
	}
	root := m.env.Root
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(root, home+"/") {
		root = "~" + strings.TrimPrefix(root, home)
	}
	if m.report.Problem != "" {
		return root + errStyle.Render(" · missing")
	}
	return root
}

func (m *model) diskText() string {
	if !m.usageOK {
		return dimStyle.Render("measuring…")
	}
	s := humanize.Bytes(m.usage.Total) + " used"
	if m.usage.Free > 0 {
		s += dimStyle.Render(" · " + humanize.Bytes(int64(m.usage.Free)) + " free")
	}
	return s
}

func (m *model) reposText() string {
	n := len(m.report.Repos)
	if n == 0 {
		return dimStyle.Render("none yet")
	}
	counts := map[string]int{}
	for _, r := range m.report.Repos {
		switch {
		case r.Syncing:
			counts["syncing"]++
		case r.Status == state.StatusFailing:
			counts["failing"]++
		case r.Stale:
			counts["stale"]++
		case r.Status == state.StatusUnreachable:
			counts["unreachable"]++
		case r.Status == state.StatusNew:
			counts["new"]++
		default:
			counts["ok"]++
		}
	}
	parts := []string{fmt.Sprint(n)}
	for _, k := range []string{"ok", "syncing", "unreachable", "new", "stale", "failing"} {
		if counts[k] == 0 {
			continue
		}
		text := fmt.Sprintf("%d %s", counts[k], k)
		switch k {
		case "ok":
			text = okStyle.Render(text)
		case "syncing":
			text = busyStyle.Render(text)
		case "failing":
			text = errStyle.Render(text)
		default:
			text = warnStyle.Render(text)
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, dimStyle.Render(" · "))
}

func (m *model) scheduleText() string {
	switch {
	case !m.agent.Installed && !m.agent.Loaded:
		return warnStyle.Render("off") + dimStyle.Render(" · press i to turn on")
	case len(m.agent.Problems) > 0:
		return warnStyle.Render("needs attention") + dimStyle.Render(" · kauri agent status")
	}
	if m.env == nil {
		return "-"
	}
	text := "every " + config.FormatDuration(time.Duration(m.env.Config.Interval))
	if next, ok := core.NextScheduled(m.report, m.env, m.agent.Loaded); ok {
		if d := next.Sub(m.now()); d > time.Minute {
			text += dimStyle.Render(" · next in " + until(d))
		} else {
			text += dimStyle.Render(" · next run due")
		}
	}
	return text
}

func (m *model) lastSyncText() string {
	switch {
	case m.report.SyncRunning || m.syncing:
		return busyStyle.Render("syncing now…")
	case m.report.LastRun != nil:
		how := "manual"
		if m.report.LastRun.Scheduled {
			how = "scheduled"
		}
		return humanize.Ago(m.report.LastRun.Started, m.now()) + dimStyle.Render(" · "+how)
	default:
		return dimStyle.Render("not yet")
	}
}

func (m *model) settingsText() string {
	if m.env == nil {
		return "-"
	}
	c := m.env.Config
	return fmt.Sprintf("%d parallel · %s timeout · stale after %s",
		c.Concurrency, config.FormatDuration(time.Duration(c.Timeout)), config.FormatDuration(time.Duration(c.StaleAfter)))
}

// until formats a positive duration as "23m", "2h" or "3d".
func until(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute)/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
}

func statusStyle(v state.View) lipgloss.Style {
	switch {
	case v.Syncing:
		return busyStyle
	case v.Status == state.StatusFailing:
		return errStyle
	case v.Stale || v.Status == state.StatusUnreachable || v.Status == state.StatusNew:
		return warnStyle
	default:
		return okStyle
	}
}

// truncate shortens s to w terminal cells, ending in "…". Widths are counted
// in cells, so wide characters such as CJK and emoji line up.
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

// truncateLeft shortens s from the start, keeping its end: repository keys
// end in the part that tells them apart, e.g. "…/team/app".
func truncateLeft(s string, w int) string {
	if w <= 0 {
		return ""
	}
	width := ansi.StringWidth(s)
	if width <= w {
		return s
	}
	// Cutting through a wide character keeps it whole, so cut one cell more
	// when that happens.
	for cut := width - w + 1; ; cut++ {
		if t := ansi.TruncateLeft(s, cut, "…"); ansi.StringWidth(t) <= w {
			return t
		}
	}
}

func pad(s string, w int) string {
	s = truncate(s, w)
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

// footer frames the key bar, or a prompt, between two horizontal rules, with
// any message above it.
func (m *model) footer(content string) string {
	rule := dimStyle.Render(strings.Repeat("─", max(m.width, 10)))
	var parts []string
	if m.flash != "" {
		style := okStyle
		if m.flashErr {
			style = errStyle
		}
		parts = append(parts, style.Width(m.width).Render(m.flash))
	}
	parts = append(parts, rule, content, rule)
	return strings.Join(parts, "\n")
}

// screen places body at the top and footer at the bottom of the terminal.
func (m *model) screen(body, footer string) string {
	gap := m.height - lipgloss.Height(body) - lipgloss.Height(footer)
	return body + strings.Repeat("\n", max(gap, 1)) + footer
}

func (m *model) listView() string {
	footer := m.footer(m.listFooter())
	head := m.header()
	var body string

	switch {
	case m.loadErr != nil:
		body = errStyle.Width(m.width).Render("Could not read the configuration: "+m.loadErr.Error()) +
			"\n" + dimStyle.Render("Fix the file and Kauri will pick up the change.")
	case m.env == nil:
		body = dimStyle.Render("Loading…")
	case len(m.report.Repos) == 0:
		body = "No repositories yet. Press " + boldStyle.Render("a") + " to add one."
	default:
		rows := m.height - lipgloss.Height(head) - lipgloss.Height(footer) - 2
		body = m.table(max(rows, 2))
	}
	return m.screen(head+"\n\n"+body, footer)
}

func (m *model) table(height int) string {
	const (
		statusW = 15
		syncW   = 10
		commitW = 13
		gap     = "  "
	)
	branchW := len("BRANCH")
	for _, r := range m.report.Repos {
		branchW = max(branchW, ansi.StringWidth(r.DefaultBranch))
	}
	branchW = min(branchW, 16)
	repoW := max(m.width-2-statusW-syncW-branchW-commitW-4*len(gap), 12)

	var lines []string
	lines = append(lines, headerStyle.Render("  "+pad("REPO", repoW)+gap+pad("STATUS", statusW)+gap+
		pad("LAST SYNC", syncW)+gap+pad("BRANCH", branchW)+gap+"LATEST COMMIT"))

	// Scroll so the cursor stays visible.
	rows := max(height-1, 1)
	first := 0
	if m.cursor >= rows {
		first = m.cursor - rows + 1
	}
	now := m.now()
	for i := first; i < len(m.report.Repos) && i < first+rows; i++ {
		r := m.report.Repos[i]
		branch, commit := "-", "-"
		if r.DefaultBranch != "" {
			branch = r.DefaultBranch
		}
		if !r.HeadCommitTime.IsZero() {
			commit = humanize.Ago(r.HeadCommitTime, now)
		}
		status := pad(r.View.Text(), statusW)
		rest := gap + pad(humanize.Ago(r.LastSuccess, now), syncW) + gap + pad(branch, branchW) + gap + pad(commit, commitW)
		key := pad(truncateLeft(r.Key, repoW), repoW)
		if i == m.cursor {
			lines = append(lines, selectedStyle.Render("› "+key+gap+status+rest))
		} else {
			lines = append(lines, "  "+key+gap+statusStyle(r.View).Render(status)+rest)
		}
	}
	if hidden := len(m.report.Repos) - rows; hidden > 0 {
		lines = append(lines, dimStyle.Render(fmt.Sprintf("  %d more · ↑/↓ to scroll", hidden)))
	}
	return strings.Join(lines, "\n")
}

// listFooter is what goes between the rules on the main screen: a prompt or
// input when one is open, otherwise the key bar.
func (m *model) listFooter() string {
	switch m.mode {
	case modeConfirmRemove:
		if r, ok := m.selected(); ok {
			return warnStyle.Render("Remove "+r.Key+"?") + "\n" +
				help("k", "remove, keep the mirror on disk", "D", "remove and delete the mirror", "esc", "cancel")
		}
	case modeConfirmUninstall:
		return warnStyle.Render("Turn off the schedule? The launchd job is removed; mirrors and settings are kept.") + "\n" +
			help("y", "yes", "n", "no")
	case modeAdd:
		lines := []string{boldStyle.Render("Add a repository"), m.input.View()}
		if m.inputOK != "" {
			lines = append(lines, errStyle.Render(m.inputOK))
		}
		return strings.Join(append(lines, help("enter", "clone and add", "esc", "cancel")), "\n")
	}
	schedule := "turn on schedule"
	if m.agent.Installed || m.agent.Loaded {
		schedule = "turn off schedule"
	}
	return lipgloss.NewStyle().Width(m.width).Render(help("↑/↓", "select", "s", "sync", "S", "sync all", "a", "add", "d", "remove",
		"enter", "details", "l", "log", "c", "settings", "i", schedule, "q", "quit"))
}

// help renders key/description pairs.
func help(pairs ...string) string {
	var items []string
	for i := 0; i+1 < len(pairs); i += 2 {
		items = append(items, boldStyle.Faint(true).Render(pairs[i])+" "+dimStyle.Render(pairs[i+1]))
	}
	return strings.Join(items, dimStyle.Render(" · "))
}

func (m *model) detailsView() string {
	r, ok := m.selected()
	if !ok {
		return m.listView()
	}
	now := m.now()
	when := func(t time.Time) string {
		if t.IsZero() {
			return "never"
		}
		return t.Local().Format("2 Jan 2006 15:04") + "  " + dimStyle.Render("("+humanize.Ago(t, now)+")")
	}

	var b strings.Builder
	b.WriteString(titleStyle.Render(r.Key) + "  " + statusStyle(r.View).Render(r.View.Text()) + "\n\n")
	row := func(label, value string) {
		b.WriteString(dimStyle.Render(pad(label, 16)) + value + "\n")
	}
	row("URL", r.URL)
	row("Mirror", r.Path)
	if size, ok := m.usage.Repos[r.Key]; ok && m.usageOK {
		row("Size", humanize.Bytes(size))
	}
	row("Last success", when(r.LastSuccess))
	row("Last attempt", when(r.LastAttempt))
	if r.ConsecutiveFailures > 0 {
		row("Failures", fmt.Sprintf("%d in a row", r.ConsecutiveFailures))
	}
	if r.DefaultBranch != "" {
		row("Default branch", r.DefaultBranch)
	}
	if r.HeadCommit != "" {
		row("Latest commit", truncate(r.HeadCommit, 12)+"  "+dimStyle.Render(humanize.Ago(r.HeadCommitTime, now)))
	}

	if r.LastError != "" && r.Status != state.StatusOK {
		b.WriteString("\n" + boldStyle.Render("Last error") + "\n")
		b.WriteString(errStyle.Width(m.width).Render(r.LastError) + "\n")
		if hint := core.Hint(fmt.Errorf("%s", r.LastError)); hint != "" {
			b.WriteString(dimStyle.Width(m.width).Render(hint) + "\n")
		}
	}

	b.WriteString("\n" + boldStyle.Render("Use this mirror") + "\n")
	b.WriteString(dimStyle.Render("In a working copy:  ") + fmt.Sprintf("git remote add kauri %q && git fetch kauri", r.Path) + "\n")
	b.WriteString(dimStyle.Render("Or a fresh clone:   ") + fmt.Sprintf("git clone %q", r.Path))

	return m.screen(b.String(), m.footer(help("esc", "back")))
}

var settingHelp = map[string]string{
	"root":        "where mirrors live",
	"interval":    "how often the scheduled sync runs (minimum 5m)",
	"concurrency": "repositories synced at the same time",
	"timeout":     "limit for each git command",
	"stale_after": "a repository without a successful sync for this long is stale",
}

func (m *model) settingsView() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Settings") + "  " + dimStyle.Render(m.svc.ConfigPath()) + "\n\n")
	if m.env != nil {
		for i, key := range config.Keys {
			value, _ := m.env.Config.Get(key)
			if i == m.setting {
				b.WriteString(selectedStyle.Render("› "+pad(key, 13)+pad(value, 24)) + " " + dimStyle.Render(settingHelp[key]) + "\n")
			} else {
				b.WriteString("  " + pad(key, 13) + pad(value, 24) + dimStyle.Render(settingHelp[key]) + "\n")
			}
		}
	}

	var content string
	if m.mode == modeEditSetting {
		lines := []string{m.input.View()}
		if m.inputOK != "" {
			lines = append(lines, errStyle.Render(m.inputOK))
		}
		content = strings.Join(append(lines, help("enter", "save", "esc", "cancel")), "\n")
	} else {
		content = help("↑/↓", "select", "enter", "edit", "esc", "back")
	}
	return m.screen(strings.TrimRight(b.String(), "\n"), m.footer(content))
}

func (m *model) logScreen() string {
	body := titleStyle.Render("Log") + "  " + dimStyle.Render(m.svc.LogPath()) + "\n\n" + m.logView.View()
	return m.screen(body, m.footer(help("↑/↓", "scroll", "pgup/pgdn", "page", "esc", "back")))
}
