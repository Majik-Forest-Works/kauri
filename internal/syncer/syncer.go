// Package syncer creates and updates Kauri's bare mirrors.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/gitx"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
)

// Refspecs fetched into every mirror: branches and tags only, so host-specific
// refs such as refs/pull/* and refs/merge-requests/* are left out.
var Refspecs = []string{"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*"}

const tmpMarker = ".kauri-tmp-"

// Syncer creates and updates mirrors under Root.
type Syncer struct {
	Git         *gitx.Runner
	Root        string
	Concurrency int
	// StatePath is the state file to record results in. Empty disables recording.
	StatePath string
	Log       *slog.Logger
	Now       func() time.Time
}

// Result is the outcome of syncing one repository.
type Result struct {
	Repo     repo.Repo
	Status   state.Status
	Err      error
	Skipped  bool // not attempted because its host was unreachable earlier in the run
	Cloned   bool // the mirror was created (or adopted) by this sync
	Duration time.Duration

	DefaultBranch  string
	HeadCommit     string
	HeadCommitTime time.Time
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Syncer) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// MirrorPath is where r's mirror lives.
func (s *Syncer) MirrorPath(r repo.Repo) string { return r.MirrorPath(s.Root) }

// Clone creates r's mirror, or adopts an existing bare repository at the
// mirror path whose origin is the same repository. Interactive attaches the
// terminal so ssh can ask about unknown host keys.
func (s *Syncer) Clone(ctx context.Context, r repo.Repo, interactive bool) Result {
	start := time.Now()
	res := Result{Repo: r, Cloned: true}
	res.Err = s.clone(ctx, r, interactive, &res)
	return s.finish(res, start)
}

// SyncRepo brings r's mirror up to date, creating it if it is missing.
func (s *Syncer) SyncRepo(ctx context.Context, r repo.Repo) Result {
	start := time.Now()
	res := Result{Repo: r}
	path := s.MirrorPath(r)

	switch _, err := os.Stat(path); {
	case errors.Is(err, fs.ErrNotExist):
		res.Cloned = true
		res.Err = s.clone(ctx, r, false, &res)
	case err != nil:
		res.Err = err
	case !s.Git.IsBareRepo(ctx, path):
		res.Err = fmt.Errorf("%s exists but is not a bare git repository; move it out of the way and Kauri will clone the repository there", path)
	default:
		res.Err = s.update(ctx, path, r.URL, false, &res)
		if res.Err != nil && isFormatMismatch(res.Err) && s.isEmpty(ctx, path) {
			// The mirror was created while the origin was empty, so its hash
			// format was a guess, and a wrong one. It holds nothing; start again.
			s.log().Info("re-creating empty mirror with the origin's hash format", "repo", r.Key())
			if err := os.RemoveAll(path); err != nil {
				res.Err = err
				break
			}
			res = Result{Repo: r, Cloned: true}
			res.Err = s.clone(ctx, r, false, &res)
		}
	}
	return s.finish(res, start)
}

func isFormatMismatch(err error) bool {
	return strings.Contains(errText(err), "mismatched algorithms")
}

// isEmpty reports whether the repository at dir has no refs at all.
func (s *Syncer) isEmpty(ctx context.Context, dir string) bool {
	out, err := s.Git.Run(ctx, dir, "for-each-ref", "--count=1")
	return err == nil && strings.TrimSpace(out) == ""
}

func (s *Syncer) finish(res Result, start time.Time) Result {
	res.Duration = time.Since(start)
	switch {
	case res.Err == nil:
		res.Status = state.StatusOK
	case gitx.IsNetwork(res.Err):
		res.Status = state.StatusUnreachable
	default:
		res.Status = state.StatusFailing
	}
	return res
}

func (s *Syncer) clone(ctx context.Context, r repo.Repo, interactive bool, res *Result) error {
	path := s.MirrorPath(r)

	if _, err := os.Stat(path); err == nil {
		if err := s.checkAdoptable(ctx, path, r); err != nil {
			return err
		}
		return s.update(ctx, path, r.URL, interactive, res)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	// Leftovers of an interrupted clone of this repository.
	if old, _ := filepath.Glob(path + tmpMarker + "*"); len(old) > 0 {
		for _, dir := range old {
			os.RemoveAll(dir)
		}
	}
	tmp, err := os.MkdirTemp(parent, filepath.Base(path)+tmpMarker)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmp)
		}
	}()

	// Mirrors must use the origin's hash format (SHA-1 or SHA-256). This is
	// also the first contact with the host, so an interactive add asks about an
	// unknown host key here.
	out, err := s.Git.RunOpts(ctx, "", gitx.Options{Interactive: interactive}, "ls-remote", "--symref", r.URL, "HEAD")
	if err != nil {
		return err
	}
	initArgs := []string{"init", "--bare", "--quiet"}
	if format := objectFormat(out); format != "" {
		initArgs = append(initArgs, "--object-format="+format)
	}
	if _, err := s.Git.Run(ctx, "", append(initArgs, tmp)...); err != nil {
		return err
	}
	if err := s.update(ctx, tmp, r.URL, interactive, res); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s appeared while cloning; not replacing it", path)
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// checkAdoptable allows an existing directory at path to be used as r's
// mirror only if it is a bare repository whose origin is r.
func (s *Syncer) checkAdoptable(ctx context.Context, path string, r repo.Repo) error {
	if !s.Git.IsBareRepo(ctx, path) {
		return fmt.Errorf("%s already exists and is not a bare git repository", path)
	}
	out, err := s.Git.Run(ctx, path, "config", "--get", "remote.origin.url")
	if err != nil {
		return fmt.Errorf("%s already exists and has no origin remote", path)
	}
	url := strings.TrimSpace(out)
	if filepath.IsAbs(url) {
		url = "file://" + url // git stores local origins as plain paths
	}
	existing, err := repo.Parse(url)
	if err != nil || !strings.EqualFold(existing.Key(), r.Key()) {
		return fmt.Errorf("%s already exists and mirrors a different repository (%s)", path, strings.TrimSpace(out))
	}
	return nil
}

// update configures the mirror at dir for url and fetches from it.
func (s *Syncer) update(ctx context.Context, dir, url string, interactive bool, res *Result) error {
	if err := s.configure(ctx, dir, url); err != nil {
		return err
	}
	opts := gitx.Options{Interactive: interactive}

	out, err := s.Git.RunOpts(ctx, dir, opts, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return err
	}
	branch := parseSymref(out)

	fetch := []string{"fetch", "--prune", "--quiet"}
	if interactive {
		fetch = []string{"fetch", "--prune", "--progress"}
	}
	if _, err := s.Git.RunOpts(ctx, dir, opts, append(fetch, "origin")...); err != nil {
		return err
	}

	if branch != "" {
		if _, err := s.Git.Run(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
			if _, err := s.Git.Run(ctx, dir, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
				return err
			}
		}
	}

	res.DefaultBranch = branch
	if out, err := s.Git.Run(ctx, dir, "log", "-1", "--format=%H%x00%cI", "HEAD"); err == nil {
		if sha, when, ok := strings.Cut(strings.TrimSpace(out), "\x00"); ok {
			res.HeadCommit = sha
			res.HeadCommitTime, _ = time.Parse(time.RFC3339, when)
		}
	}
	return nil
}

// configure points origin at url with Kauri's refspecs, writing only what differs.
func (s *Syncer) configure(ctx context.Context, dir, url string) error {
	current, _ := s.Git.Run(ctx, dir, "config", "--get", "remote.origin.url")
	if strings.TrimSpace(current) != url {
		if _, err := s.Git.Run(ctx, dir, "config", "remote.origin.url", url); err != nil {
			return err
		}
	}
	out, _ := s.Git.Run(ctx, dir, "config", "--get-all", "remote.origin.fetch")
	if slices.Equal(strings.Fields(out), Refspecs) {
		return nil
	}
	s.Git.Run(ctx, dir, "config", "--unset-all", "remote.origin.fetch")
	for _, spec := range Refspecs {
		if _, err := s.Git.Run(ctx, dir, "config", "--add", "remote.origin.fetch", spec); err != nil {
			return err
		}
	}
	return nil
}

// objectFormat infers the hash format from object IDs in ls-remote output:
// "sha1", "sha256", or "" when there are none (an empty repository).
func objectFormat(out string) string {
	for _, line := range strings.Split(out, "\n") {
		oid, _, ok := strings.Cut(line, "\t")
		if !ok || strings.HasPrefix(oid, "ref: ") {
			continue
		}
		switch len(oid) {
		case 40:
			return "sha1"
		case 64:
			return "sha256"
		}
	}
	return ""
}

// parseSymref extracts the branch from `git ls-remote --symref origin HEAD`,
// whose output starts with "ref: refs/heads/main\tHEAD".
func parseSymref(out string) string {
	for _, line := range strings.Split(out, "\n") {
		ref, ok := strings.CutPrefix(line, "ref: ")
		if !ok {
			continue
		}
		ref, _, _ = strings.Cut(ref, "\t")
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			return branch
		}
	}
	return ""
}

// RunOptions change how Run behaves.
type RunOptions struct {
	// Scheduled marks the run as started by launchd, for the state file.
	Scheduled bool
	// OnStart and OnResult, when set, are called as each repository starts and
	// finishes. Calls are never concurrent.
	OnStart  func(repo.Repo)
	OnResult func(Result)
}

// Run syncs repos with a pool of workers, records the results in the state
// file and returns them in the order of repos. Once a host proves unreachable,
// its remaining repositories are skipped. Repositories not finished because
// ctx was cancelled are left out of the results and keep their previous state.
func (s *Syncer) Run(ctx context.Context, repos []repo.Repo, opts RunOptions) []Result {
	workers := min(max(s.Concurrency, 1), max(len(repos), 1))
	s.recordRun(func(st *state.State) {
		st.LastRun = &state.Run{Started: s.now(), Scheduled: opts.Scheduled}
		if opts.Scheduled {
			st.LastScheduled = st.LastRun.Started
		}
	})
	s.log().Info("sync started", "repos", len(repos), "scheduled", opts.Scheduled)

	var (
		mu        sync.Mutex
		results   = make([]*Result, len(repos))
		downHosts = map[string]string{}
		jobs      = make(chan int)
		wg        sync.WaitGroup
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				r := repos[i]
				if ctx.Err() != nil {
					continue
				}

				mu.Lock()
				down, isDown := downHosts[r.Host]
				if !isDown && opts.OnStart != nil {
					opts.OnStart(r)
				}
				mu.Unlock()

				var res Result
				if isDown {
					res = Result{
						Repo: r, Status: state.StatusUnreachable, Skipped: true,
						Err: fmt.Errorf("skipped: %s was unreachable earlier in this run (%s)", r.Host, down),
					}
				} else {
					s.record(r.Key(), func(st *state.State) { st.SetInProgress(r.Key(), true) })
					res = s.SyncRepo(ctx, r)
				}

				if ctx.Err() != nil {
					s.record(r.Key(), func(st *state.State) { st.SetInProgress(r.Key(), false) })
					continue
				}
				s.Record(res)
				s.logResult(res)

				mu.Lock()
				if res.Status == state.StatusUnreachable && !res.Skipped {
					downHosts[r.Host] = gitx.Summary(errText(res.Err))
				}
				results[i] = &res
				if opts.OnResult != nil {
					opts.OnResult(res)
				}
				mu.Unlock()
			}
		}()
	}
	for i := range repos {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	s.recordRun(func(st *state.State) {
		if st.LastRun != nil {
			st.LastRun.Finished = s.now()
		}
	})
	out := make([]Result, 0, len(repos))
	for _, r := range results {
		if r != nil {
			out = append(out, *r)
		}
	}
	s.log().Info("sync finished", "synced", len(out))
	return out
}

func errText(err error) string {
	var ge *gitx.Error
	if errors.As(err, &ge) {
		return ge.Stderr
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func (s *Syncer) logResult(res Result) {
	attrs := []any{"repo", res.Repo.Key(), "status", string(res.Status), "duration", res.Duration.Round(time.Millisecond)}
	if res.Err == nil {
		if res.Cloned {
			attrs = append(attrs, "cloned", true)
		}
		s.log().Info("repo synced", attrs...)
		return
	}
	attrs = append(attrs, "error", res.Err.Error())
	if stderr := strings.TrimSpace(errText(res.Err)); stderr != "" && stderr != res.Err.Error() {
		attrs = append(attrs, "stderr", stderr)
	}
	s.log().Warn("repo sync failed", attrs...)
}

// Record stores res in the state file.
func (s *Syncer) Record(res Result) {
	key := res.Repo.Key()
	now := s.now()
	s.record(key, func(st *state.State) {
		st.SetInProgress(key, false)
		rs := st.Repo(key)
		rs.Status = res.Status
		rs.LastAttempt = now
		if res.Err == nil {
			rs.LastSuccess = now
			rs.LastError = ""
			rs.ConsecutiveFailures = 0
			rs.DefaultBranch = res.DefaultBranch
			rs.HeadCommit = res.HeadCommit
			rs.HeadCommitTime = res.HeadCommitTime
		} else {
			rs.LastError = res.Err.Error()
			rs.ConsecutiveFailures++
		}
	})
}

func (s *Syncer) record(key string, fn func(*state.State)) {
	if s.StatePath == "" {
		return
	}
	if err := state.Update(s.StatePath, fn); err != nil {
		s.log().Error("could not update state", "repo", key, "error", err)
	}
}

func (s *Syncer) recordRun(fn func(*state.State)) { s.record("", fn) }
