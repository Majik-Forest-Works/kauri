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

// Report is the status of every configured repository.
type Report struct {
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
		Every:   time.Duration(e.Config.Interval),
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

	if want := time.Duration(e.Config.Interval); st.Plist.Every != want {
		problems = append(problems, fmt.Sprintf("The job runs every %s but the config says %s. Run `kauri agent install` to update it.",
			config.FormatDuration(st.Plist.Every), config.FormatDuration(want)))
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

// NextScheduled estimates when launchd will next run the job: an interval
// after the last scheduled run. It returns false when that is unknown.
func NextScheduled(rep Report, e *Env, agentLoaded bool) (time.Time, bool) {
	if !agentLoaded || rep.LastScheduled.IsZero() {
		return time.Time{}, false
	}
	return rep.LastScheduled.Add(time.Duration(e.Config.Interval)), true
}
