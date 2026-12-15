// Package core holds Kauri's operations: loading the configuration, syncing,
// adding and removing repositories, changing settings and managing the launchd
// job. The CLI and the TUI are both thin layers over it.
package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/agent"
	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/gitx"
	"github.com/Majik-Forest-Works/kauri/internal/lock"
	"github.com/Majik-Forest-Works/kauri/internal/logging"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
	"github.com/Majik-Forest-Works/kauri/internal/syncer"
)

// SyncLockName is the lock file held for the whole of a sync run.
const SyncLockName = "kauri.lock"

// ErrSyncRunning is returned when a sync is already running.
var ErrSyncRunning = errors.New("a sync is already running")

// Service performs Kauri's operations. Fields left empty get defaults.
type Service struct {
	// ConfigDir holds config.toml, state.json and the sync lock. Empty means config.Dir().
	ConfigDir string
	// LogDir is where kauri.log goes. Empty means logging.Dir().
	LogDir string
	// Agent manages the launchd job. Nil means the real launchd.
	Agent *agent.Manager
	// Program returns the path the launchd job should run. Nil means agent.ResolveProgram.
	Program func() (string, error)
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time

	mu        sync.Mutex // guards logger, logCloser and Agent after Init
	logger    *slog.Logger
	logCloser io.Closer
}

// Init fills in defaults. It is called by the other methods as needed.
func (s *Service) Init() error {
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Program == nil {
		s.Program = agent.ResolveProgram
	}
	if s.ConfigDir == "" {
		dir, err := config.Dir()
		if err != nil {
			return err
		}
		s.ConfigDir = dir
	}
	if s.LogDir == "" {
		dir, err := logging.Dir()
		if err != nil {
			return err
		}
		s.LogDir = dir
	}
	return nil
}

func (s *Service) ConfigPath() string   { return filepath.Join(s.ConfigDir, config.FileName) }
func (s *Service) StatePath() string    { return filepath.Join(s.ConfigDir, state.FileName) }
func (s *Service) SyncLockPath() string { return filepath.Join(s.ConfigDir, SyncLockName) }
func (s *Service) LogPath() string      { return filepath.Join(s.LogDir, logging.FileName) }

// SyncRunning reports whether any process, this one included, is syncing.
func (s *Service) SyncRunning() bool { return lock.IsHeld(s.SyncLockPath()) }

// Log returns the logger for kauri.log, opening it on first use. Only
// operations that change something log, so reading status never creates the
// file. If the log cannot be opened, messages are dropped.
func (s *Service) Log() *slog.Logger {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logger != nil {
		return s.logger
	}
	s.logger = logging.Discard()
	if s.LogDir != "" {
		if l, c, err := logging.Open(s.LogDir); err == nil {
			s.logger, s.logCloser = l, c
		}
	}
	return s.logger
}

// Close closes the log.
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logCloser != nil {
		s.logCloser.Close()
		s.logCloser = nil
	}
	s.logger = nil
}

func (s *Service) agentManager() (*agent.Manager, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Agent != nil {
		return s.Agent, nil
	}
	m, err := agent.NewManager()
	if err != nil {
		return nil, err
	}
	s.Agent = m
	return m, nil
}

// Env is the current configuration with its derived values.
type Env struct {
	Config *config.Config
	Root   string
	Repos  []repo.Repo
}

// Find resolves a repository from its key or a unique ending of it.
func (e *Env) Find(query string) (repo.Repo, error) { return repo.Find(e.Repos, query) }

// Load reads the configuration.
func (s *Service) Load() (*Env, error) {
	if err := s.Init(); err != nil {
		return nil, err
	}
	cfg, err := config.Load(s.ConfigPath())
	if err != nil {
		return nil, err
	}
	root, err := cfg.RootPath()
	if err != nil {
		return nil, err
	}
	repos, err := cfg.Repos()
	if err != nil {
		return nil, err
	}
	return &Env{Config: cfg, Root: root, Repos: repos}, nil
}

// Syncer returns a syncer for the configuration in e.
func (s *Service) Syncer(e *Env) *syncer.Syncer {
	return &syncer.Syncer{
		Git:         &gitx.Runner{Timeout: time.Duration(e.Config.Timeout)},
		Root:        e.Root,
		Concurrency: e.Config.Concurrency,
		StatePath:   s.StatePath(),
		Log:         s.Log(),
		Now:         s.Now,
	}
}

// Sync syncs repos, or every configured repository when repos is nil. It
// returns ErrSyncRunning if another sync holds the lock.
func (s *Service) Sync(ctx context.Context, e *Env, repos []repo.Repo, opts syncer.RunOptions) ([]syncer.Result, error) {
	full := repos == nil
	if full {
		repos = e.Repos
	}
	l, err := lock.TryAcquire(s.SyncLockPath())
	if errors.Is(err, lock.ErrHeld) {
		return nil, ErrSyncRunning
	} else if err != nil {
		return nil, err
	}
	defer l.Release()

	if err := s.checkRoot(e); err != nil {
		return nil, err
	}
	if full {
		// Forget repositories that are no longer configured.
		keys := make([]string, len(e.Repos))
		for i, r := range e.Repos {
			keys[i] = r.Key()
		}
		if err := state.Update(s.StatePath(), func(st *state.State) { st.Retain(keys) }); err != nil {
			return nil, err
		}
	}
	return s.Syncer(e).Run(ctx, repos, opts), nil
}

// checkRoot refuses to sync into a mirror folder that has disappeared while
// repositories had been synced into it, as when it is on a disk that isn't
// connected: syncing would quietly start again from nothing, elsewhere.
func (s *Service) checkRoot(e *Env) error {
	if _, err := os.Stat(e.Root); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	st, err := state.Load(s.StatePath())
	if err != nil {
		return nil
	}
	for _, r := range e.Repos {
		if rs := st.Repos[r.Key()]; rs != nil && !rs.LastSuccess.IsZero() {
			return fmt.Errorf("%w: %s. If it is on a disk that isn't connected, connect it. "+
				"To start again from nothing, create the folder", ErrRootMissing, e.Root)
		}
	}
	return nil
}

// ErrRootMissing is returned when the mirror folder has gone missing.
var ErrRootMissing = errors.New("the mirror folder is missing")

// Add clones r's mirror and, once that has succeeded, adds r to the config.
// onClone, if set, is called with the mirror path before cloning starts.
func (s *Service) Add(ctx context.Context, r repo.Repo, interactive bool, onClone func(path string)) (syncer.Result, error) {
	e, err := s.Load()
	if err != nil {
		return syncer.Result{}, err
	}
	// Check for a duplicate before spending time on the clone.
	if err := e.Config.Add(r); err != nil {
		return syncer.Result{}, err
	}
	if err := s.checkRoot(e); err != nil {
		return syncer.Result{}, err
	}
	sy := s.Syncer(e)
	path := sy.MirrorPath(r)
	if onClone != nil {
		onClone(path)
	}
	res := sy.Clone(ctx, r, interactive)
	if res.Err != nil {
		if ctx.Err() == nil {
			s.Log().Warn("add failed", "repo", r.Key(), "url", r.URL, "error", res.Err)
		}
		return res, res.Err
	}
	if err := config.Update(s.ConfigPath(), func(c *config.Config) error { return c.Add(r) }); err != nil {
		return res, err
	}
	sy.Record(res)
	s.Log().Info("repo added", "repo", r.Key(), "url", r.URL, "path", path)
	return res, nil
}

// Hint suggests a fix for common clone and sync failures, or returns "".
func Hint(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	var ge *gitx.Error
	if errors.As(err, &ge) {
		msg = strings.ToLower(ge.Stderr)
	}
	switch {
	case strings.Contains(msg, strings.ToLower(syncer.ErrOriginEmpty.Error())):
		return "If the origin was emptied on purpose, run `kauri sync --allow-empty <repo>` to empty the mirror too."
	case strings.Contains(msg, "host key verification failed"):
		return "ssh does not know this host's key yet. Run `kauri add` from a terminal, or connect once with ssh to accept it."
	case strings.Contains(msg, "permission denied (publickey"):
		return "Check that your SSH key has access to this repository."
	case strings.Contains(msg, "repository not found"), strings.Contains(msg, "does not appear to be a git repository"):
		return "Check the URL, and that your account has access to the repository."
	case strings.Contains(msg, "permission denied"):
		return "Check that you can write to the mirror folder (`kauri config get root`)."
	}
	return ""
}

// Remove stops syncing r. With deleteFiles it also deletes the mirror, which
// is refused while a sync is running.
func (s *Service) Remove(ctx context.Context, e *Env, r repo.Repo, deleteFiles bool) error {
	path := r.MirrorPath(e.Root)
	if deleteFiles {
		l, err := lock.TryAcquire(s.SyncLockPath())
		if errors.Is(err, lock.ErrHeld) {
			return fmt.Errorf("%w; try again when it has finished", ErrSyncRunning)
		} else if err != nil {
			return err
		}
		defer l.Release()
		// Check before changing the config, so a refusal changes nothing.
		if err := checkDeletable(ctx, e.Root, path); err != nil {
			return err
		}
	}

	if err := config.Update(s.ConfigPath(), func(c *config.Config) error {
		if !c.Remove(r.Key()) {
			return fmt.Errorf("%s is not in the config", r.Key())
		}
		return nil
	}); err != nil {
		return err
	}
	if err := state.Update(s.StatePath(), func(st *state.State) {
		delete(st.Repos, r.Key())
		st.SetInProgress(r.Key(), false)
	}); err != nil {
		return err
	}
	s.Log().Info("repo removed", "repo", r.Key(), "delete", deleteFiles)
	if deleteFiles {
		return deleteMirror(ctx, e.Root, path)
	}
	return nil
}

// checkDeletable refuses to delete anything but a bare repository inside
// root. A path that doesn't exist is fine: there is nothing to delete.
func checkDeletable(ctx context.Context, root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing to delete %s: it is not inside %s", path, root)
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if !(&gitx.Runner{}).IsBareRepo(ctx, path) {
		return fmt.Errorf("refusing to delete %s: it is not a bare git repository", path)
	}
	return nil
}

// deleteMirror removes a mirror, if checkDeletable allows it, then removes
// parent directories left empty.
func deleteMirror(ctx context.Context, root, path string) error {
	if err := checkDeletable(ctx, root, path); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	for dir := filepath.Dir(path); dir != root && strings.HasPrefix(dir, root); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // fails when not empty
			break
		}
	}
	return nil
}

// SetResult describes the effects of changing a setting.
type SetResult struct {
	Value string // the new value, as Get shows it

	// RootMoved is set when root changed and the old root holds files, which
	// are not moved.
	RootMoved        bool
	OldRoot, NewRoot string
}

// Set changes a setting. The launchd job reads the interval from the config
// each time it runs, so it needs no update.
func (s *Service) Set(ctx context.Context, key, value string) (SetResult, error) {
	before, err := s.Load()
	if err != nil {
		return SetResult{}, err
	}
	if err := config.Update(s.ConfigPath(), func(c *config.Config) error { return c.Set(key, value) }); err != nil {
		return SetResult{}, err
	}
	after, err := s.Load()
	if err != nil {
		return SetResult{}, err
	}
	res := SetResult{OldRoot: before.Root, NewRoot: after.Root}
	res.Value, _ = after.Config.Get(key)
	s.Log().Info("setting changed", "setting", key, "value", res.Value)

	if key == "root" && after.Root != before.Root {
		if entries, err := os.ReadDir(before.Root); err == nil && len(entries) > 0 {
			res.RootMoved = true
		}
	}
	return res, nil
}
