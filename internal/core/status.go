package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/agent"
	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/logging"
	"github.com/Majik-Forest-Works/kauri/internal/state"
)

// ReportVersion is the version of Report's JSON form (`kauri status --json`).
// It changes only when a field is removed or changes meaning.
const ReportVersion = 1

// Report is the status of every configured repository.
type Report struct {
	Version int `json:"version"`
	// Problem is a problem with Kauri as a whole, such as a missing mirror
	// folder, or empty.
	Problem       string       `json:"problem,omitempty"`
	SyncRunning   bool         `json:"sync_running"`
	LastRun       *state.Run   `json:"last_run,omitempty"`
	LastScheduled time.Time    `json:"last_scheduled,omitzero"`
	Healthy       bool         `json:"healthy"`
	Repos         []RepoStatus `json:"repos"`
}

// RepoStatus is one repository in a Report.
type RepoStatus struct {
	state.View
	URL     string `json:"url"`
	Path    string `json:"path"`
	Healthy bool   `json:"healthy"`
}

// Status reports on the repositories in e.
func (s *Service) Status(e *Env) (Report, error) {
	st, err := state.Load(s.StatePath())
	if err != nil {
		return Report{}, err
	}
	now := s.Now()
	rep := Report{
		Version:       ReportVersion,
		SyncRunning:   s.SyncRunning(),
		LastRun:       st.LastRun,
		LastScheduled: st.LastScheduled,
		Healthy:       true,
		Repos:         []RepoStatus{},
	}
	for _, r := range e.Repos {
		v := st.Derive(r.Key(), now, time.Duration(e.Config.StaleAfter), rep.SyncRunning)
		rs := RepoStatus{View: v, URL: r.URL, Path: r.MirrorPath(e.Root), Healthy: v.Healthy()}
		rep.Healthy = rep.Healthy && rs.Healthy
		rep.Repos = append(rep.Repos, rs)
	}
	if err := s.checkRoot(e); err != nil {
		rep.Problem = err.Error()
		rep.Healthy = false
	}
	return rep, nil
}

// AgentSpec describes the launchd job for the current binary and config.
func (s *Service) AgentSpec(e *Env) (agent.Spec, error) {
	if err := s.Init(); err != nil {
		return agent.Spec{}, err
	}
	program, err := s.Program()
	if err != nil {
		return agent.Spec{}, err
	}
	return agent.Spec{
		Program: program,
		Args:    []string{"sync", "--scheduled"},
		Every:   agent.CheckEvery,
		Env: map[string]string{
			"PATH":             agent.SearchPath(),
			"KAURI_CONFIG_DIR": s.ConfigDir,
			"KAURI_LOG_DIR":    s.LogDir,
		},
		LogFile: filepath.Join(s.LogDir, logging.LaunchdLogName),
	}, nil
}

// InstallAgent installs or updates the launchd job and starts it.
func (s *Service) InstallAgent(ctx context.Context, e *Env) (agent.Spec, error) {
	spec, err := s.AgentSpec(e)
	if err != nil {
		return spec, err
	}
	m, err := s.agentManager()
	if err != nil {
		return spec, err
	}
	if err := m.Install(ctx, spec); err != nil {
		return spec, err
	}
	s.Log().Info("launchd job installed", "program", spec.Program, "interval", config.FormatDuration(spec.Every))
	return spec, nil
}

// UninstallAgent removes the launchd job and reports whether there was one.
func (s *Service) UninstallAgent(ctx context.Context) (bool, error) {
	m, err := s.agentManager()
	if err != nil {
		return false, err
	}
	st, err := m.Status(ctx)
	if err != nil {
		return false, err
	}
	if !st.Installed && !st.Loaded {
		return false, nil
	}
	if err := m.Uninstall(ctx); err != nil {
		return true, err
	}
	s.Log().Info("launchd job uninstalled")
	return true, nil
}

// AgentState is the launchd job's status with any problems that need a reinstall.
type AgentState struct {
	agent.Status
	Problems []string
}

// Healthy reports whether the job is loaded and needs nothing.
func (a AgentState) Healthy() bool { return a.Loaded && len(a.Problems) == 0 }

// AgentStatus inspects the launchd job.
func (s *Service) AgentStatus(ctx context.Context, e *Env) (AgentState, error) {
	if err := s.Init(); err != nil {
		return AgentState{}, err
	}
	m, err := s.agentManager()
	if err != nil {
		return AgentState{}, err
	}
	st, err := m.Status(ctx)
	if err != nil {
		return AgentState{}, err
	}
	return AgentState{Status: st, Problems: s.agentProblems(e, st)}, nil
}

func (s *Service) agentProblems(e *Env, st agent.Status) []string {
	var problems []string
	switch {
	case !st.Installed && !st.Loaded:
		return nil
	case !st.Installed:
		return []string{"launchd has the job loaded but its plist is missing. Run `kauri agent install` to fix it."}
	case st.PlistErr != nil:
		return []string{fmt.Sprintf("The plist cannot be read (%v). Run `kauri agent install` to rewrite it.", st.PlistErr)}
	case !st.Loaded:
		problems = append(problems, "The plist exists but launchd has not loaded it. Run `kauri agent install` to load it.")
	}

	if st.Plist.Every != agent.CheckEvery {
		problems = append(problems, "The job was installed by an older version of Kauri. Run `kauri agent install` to update it.")
	}
	if st.Plist.Program != "" {
		if _, err := os.Stat(st.Plist.Program); errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, fmt.Sprintf("The job runs %s, which no longer exists. Run `kauri agent install` from the kauri you want it to use.", st.Plist.Program))
		} else if current, err := s.Program(); err == nil && current != st.Plist.Program {
			problems = append(problems, fmt.Sprintf("The job runs %s, but this is %s. Run `kauri agent install` if the job should use this one.", st.Plist.Program, current))
		}
	}
	if dir := st.Plist.Env["KAURI_CONFIG_DIR"]; dir != "" && dir != s.ConfigDir {
		problems = append(problems, fmt.Sprintf("The job uses the config in %s, but this command uses %s.", dir, s.ConfigDir))
	}
	return problems
}

// ScheduledDue reports whether a run started by launchd should sync now: when
// there has been no scheduled sync yet, or the last one started at least an
// interval ago (or OfflineRetry ago, if it found every host unreachable). Half a check period of tolerance keeps an hourly sync hourly
// when a check lands just before the hour is up. A last run in the future
// (the clock was set back) counts as due.
func (s *Service) ScheduledDue(e *Env) bool {
	if err := s.Init(); err != nil {
		return true
	}
	st, err := state.Load(s.StatePath())
	if err != nil || st.LastScheduled.IsZero() {
		return true
	}
	elapsed := s.Now().Sub(st.LastScheduled)
	if elapsed < 0 || elapsed >= time.Duration(e.Config.Interval)-agent.CheckEvery/2 {
		return true
	}
	// A scheduled run that found every host unreachable, typically because
	// it started before the network was up after waking, is retried sooner.
	offline := st.LastRun != nil && st.LastRun.Scheduled && st.LastRun.Offline
	return offline && elapsed >= OfflineRetry-agent.CheckEvery/2
}

// SkipScheduled records a scheduled run that could not start, so the next
// attempt is an interval later rather than at the next check.
func (s *Service) SkipScheduled() {
	now := s.Now()
	state.Update(s.StatePath(), func(st *state.State) { st.LastScheduled = now })
}

// OfflineRetry is how soon a scheduled sync that found every repository
// unreachable is tried again.
const OfflineRetry = 15 * time.Minute

// NextScheduled estimates when the next scheduled sync will run: an interval
// after the last one, give or take a check period. It returns false when that
// is unknown.
func NextScheduled(rep Report, e *Env, agentLoaded bool) (time.Time, bool) {
	if !agentLoaded || rep.LastScheduled.IsZero() {
		return time.Time{}, false
	}
	return rep.LastScheduled.Add(time.Duration(e.Config.Interval)), true
}
