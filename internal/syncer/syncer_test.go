package syncer

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/gitx"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
)

// fixture is an origin repository with a working clone to make changes in.
type fixture struct {
	t      *testing.T
	origin string // bare origin repository
	work   string // working clone of origin
	repo   repo.Repo
	s      *Syncer
}

// isolateGit keeps the user's git configuration out of the tests.
func isolateGit(t *testing.T) {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	cfg := "[user]\n\tname = Kauri Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n"
	if err := os.WriteFile(global, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH_COMMAND", "ssh")
}

func newFixture(t *testing.T) *fixture {
	return newFixtureFormat(t, "sha1", true)
}

// newFixtureFormat creates the origin with the given hash format, with or
// without a first commit and tag.
func newFixtureFormat(t *testing.T, format string, populate bool) *fixture {
	t.Helper()
	isolateGit(t)
	base := t.TempDir()
	f := &fixture{t: t, origin: filepath.Join(base, "origins", "acme", "shop.git"), work: filepath.Join(base, "work")}
	f.git("", "init", "--bare", "-q", "--object-format="+format, f.origin)
	f.git("", "clone", "-q", f.origin, f.work)
	if populate {
		f.commit("first")
		f.git(f.work, "tag", "v1")
		f.git(f.work, "push", "-q", "origin", "main", "v1")
	}

	r, err := repo.Parse("file://" + f.origin)
	if err != nil {
		t.Fatal(err)
	}
	f.repo = r
	f.s = &Syncer{
		Git:         &gitx.Runner{Timeout: 30 * time.Second},
		Root:        filepath.Join(base, "mirrors"),
		Concurrency: 2,
		StatePath:   filepath.Join(base, "state.json"),
	}
	return f
}

func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) commit(msg string) string {
	f.t.Helper()
	f.git(f.work, "commit", "-q", "--allow-empty", "-m", msg)
	return f.git(f.work, "rev-parse", "HEAD")
}

func (f *fixture) mirror() string { return f.s.MirrorPath(f.repo) }

// refs returns the mirror's refs as name => object id.
func (f *fixture) refs() map[string]string {
	f.t.Helper()
	refs := map[string]string{}
	out := f.git(f.mirror(), "for-each-ref", "--format=%(refname) %(objectname)")
	for _, line := range strings.Split(out, "\n") {
		if name, sha, ok := strings.Cut(line, " "); ok {
			refs[name] = sha
		}
	}
	return refs
}

func (f *fixture) sync() Result {
	f.t.Helper()
	return f.s.SyncRepo(context.Background(), f.repo)
}

func (f *fixture) mustSync() Result {
	f.t.Helper()
	res := f.sync()
	if res.Err != nil || res.Status != state.StatusOK {
		f.t.Fatalf("sync failed: %s %v", res.Status, res.Err)
	}
	return res
}

func TestCloneAndUpdate(t *testing.T) {
	f := newFixture(t)
	head := f.git(f.work, "rev-parse", "HEAD")

	res := f.mustSync()
	if !res.Cloned {
		t.Error("first sync did not report a clone")
	}
	if res.DefaultBranch != "main" || res.HeadCommit != head || res.HeadCommitTime.IsZero() {
		t.Errorf("result = %+v", res)
	}
	if !f.s.Git.IsBareRepo(context.Background(), f.mirror()) {
		t.Fatal("mirror is not a bare repository")
	}
	refs := f.refs()
	if refs["refs/heads/main"] != head || refs["refs/tags/v1"] == "" || len(refs) != 2 {
		t.Errorf("refs after clone = %v", refs)
	}
	if got := f.git(f.mirror(), "symbolic-ref", "HEAD"); got != "refs/heads/main" {
		t.Errorf("mirror HEAD = %s", got)
	}
	if leftovers := tmpClones(f); len(leftovers) > 0 {
		t.Errorf("temporary clone left behind: %v", leftovers)
	}

	// New commits, a new branch and a new tag.
	next := f.commit("second")
	f.git(f.work, "branch", "feature")
	f.git(f.work, "tag", "v2")
	f.git(f.work, "push", "-q", "origin", "main", "feature", "v2")

	res = f.mustSync()
	if res.Cloned {
		t.Error("second sync reported a clone")
	}
	refs = f.refs()
	if refs["refs/heads/main"] != next || refs["refs/heads/feature"] != next || refs["refs/tags/v2"] == "" {
		t.Errorf("refs after update = %v", refs)
	}
	if res.HeadCommit != next {
		t.Errorf("head commit = %s, want %s", res.HeadCommit, next)
	}
}

func TestForcePushDeletedBranchAndTag(t *testing.T) {
	f := newFixture(t)
	f.git(f.work, "branch", "old")
	f.git(f.work, "push", "-q", "origin", "old")
	f.mustSync()

	f.git(f.work, "commit", "-q", "--amend", "--allow-empty", "-m", "rewritten")
	rewritten := f.git(f.work, "rev-parse", "HEAD")
	f.git(f.work, "push", "-q", "--force", "origin", "main")
	f.git(f.work, "push", "-q", "origin", "--delete", "old", "v1")

	f.mustSync()
	refs := f.refs()
	if refs["refs/heads/main"] != rewritten {
		t.Errorf("force-push not mirrored: main = %s, want %s", refs["refs/heads/main"], rewritten)
	}
	if _, ok := refs["refs/heads/old"]; ok {
		t.Error("deleted branch still in mirror")
	}
	if _, ok := refs["refs/tags/v1"]; ok {
		t.Error("deleted tag still in mirror")
	}
}

func TestDefaultBranchRename(t *testing.T) {
	f := newFixture(t)
	f.mustSync()

	f.git(f.work, "branch", "-m", "main", "trunk")
	f.git(f.work, "push", "-q", "origin", "trunk")
	f.git(f.origin, "symbolic-ref", "HEAD", "refs/heads/trunk")
	f.git(f.work, "push", "-q", "origin", "--delete", "main")

	res := f.mustSync()
	if res.DefaultBranch != "trunk" {
		t.Errorf("default branch = %q", res.DefaultBranch)
	}
	if got := f.git(f.mirror(), "symbolic-ref", "HEAD"); got != "refs/heads/trunk" {
		t.Errorf("mirror HEAD = %s", got)
	}

	// A clone of the mirror checks out the new default branch.
	clone := filepath.Join(t.TempDir(), "clone")
	f.git("", "clone", "-q", f.mirror(), clone)
	if got := f.git(clone, "branch", "--show-current"); got != "trunk" {
		t.Errorf("clone of mirror checked out %q", got)
	}
}

func TestHostRefsAreNotMirrored(t *testing.T) {
	f := newFixture(t)
	head := f.git(f.work, "rev-parse", "HEAD")
	f.git(f.origin, "update-ref", "refs/pull/1/head", head)
	f.git(f.origin, "update-ref", "refs/merge-requests/1/head", head)
	f.mustSync()
	for name := range f.refs() {
		if !strings.HasPrefix(name, "refs/heads/") && !strings.HasPrefix(name, "refs/tags/") {
			t.Errorf("unexpected ref in mirror: %s", name)
		}
	}
}

func TestOriginGoneKeepsMirror(t *testing.T) {
	f := newFixture(t)
	f.mustSync()
	before := f.refs()

	if err := os.RemoveAll(f.origin); err != nil {
		t.Fatal(err)
	}
	res := f.sync()
	if res.Status != state.StatusFailing || res.Err == nil {
		t.Fatalf("status = %s, err = %v", res.Status, res.Err)
	}
	if !strings.Contains(res.Err.Error(), "does not appear to be a git repository") {
		t.Errorf("error = %v", res.Err)
	}
	after := f.refs()
	if len(after) != len(before) || after["refs/heads/main"] != before["refs/heads/main"] {
		t.Errorf("mirror changed after origin disappeared: %v", after)
	}
}

func TestPathIsNotAMirror(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.mirror(), 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(f.mirror(), "notes.txt")
	os.WriteFile(keep, []byte("mine"), 0o644)

	res := f.sync()
	if res.Status != state.StatusFailing || !strings.Contains(res.Err.Error(), "not a bare git repository") {
		t.Errorf("status = %s, err = %v", res.Status, res.Err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("existing file was touched")
	}
}

func TestCloneAdoptsExistingMirror(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(filepath.Dir(f.mirror()), 0o755)
	f.git("", "clone", "-q", "--mirror", f.origin, f.mirror())

	res := f.s.Clone(context.Background(), f.repo, false)
	if res.Err != nil {
		t.Fatalf("adopt failed: %v", res.Err)
	}
	specs := strings.Fields(f.git(f.mirror(), "config", "--get-all", "remote.origin.fetch"))
	if strings.Join(specs, " ") != strings.Join(Refspecs, " ") {
		t.Errorf("refspecs after adopting = %v", specs)
	}
}

func TestCloneRefusesForeignRepo(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(filepath.Dir(f.mirror()), 0o755)
	f.git("", "init", "--bare", "-q", f.mirror())
	f.git(f.mirror(), "remote", "add", "origin", "git@github.com:someone/else.git")

	res := f.s.Clone(context.Background(), f.repo, false)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "different repository") {
		t.Errorf("err = %v", res.Err)
	}
}

func TestFailedCloneLeavesNothing(t *testing.T) {
	f := newFixture(t)
	r, _ := repo.Parse("file://" + filepath.Join(t.TempDir(), "missing.git"))
	res := f.s.Clone(context.Background(), r, false)
	if res.Err == nil {
		t.Fatal("clone of a missing origin succeeded")
	}
	// Not even the host directory is created.
	if _, err := os.Stat(filepath.Join(f.s.Root, r.Host)); !os.IsNotExist(err) {
		t.Errorf("%s exists after a failed clone", r.Host)
	}
	if leftovers := tmpClones(f); len(leftovers) > 0 {
		t.Errorf("temporary clone left behind: %v", leftovers)
	}
}

// An interrupted clone's leftovers are cleaned up by the next clone.
func TestCloneCleansUpInterruptedClone(t *testing.T) {
	f := newFixture(t)
	stale := filepath.Join(f.s.Root, TmpDir, tmpID(f.repo)+"-12345")
	os.MkdirAll(filepath.Join(stale, "mirror.git"), 0o755)
	other := filepath.Join(f.s.Root, TmpDir, "0123456789abcdef-1")
	os.MkdirAll(other, 0o755)

	f.mustSync()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("leftover of an interrupted clone was not removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("another repository's clone in progress was removed")
	}
}

// tmpClones lists clones in progress or left behind (lock files aside).
func tmpClones(f *fixture) []string {
	entries, _ := os.ReadDir(filepath.Join(f.s.Root, TmpDir))
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs
}

// An origin whose branches and tags have all gone keeps the mirror, unless
// the sync allows it.
func TestEmptiedOriginKeepsMirror(t *testing.T) {
	f := newFixture(t)
	f.mustSync()
	before := f.refs()

	f.git(f.origin, "update-ref", "-d", "refs/heads/main")
	f.git(f.origin, "update-ref", "-d", "refs/tags/v1")

	res := f.sync()
	if !errors.Is(res.Err, ErrOriginEmpty) || res.Status != state.StatusFailing {
		t.Fatalf("sync of an emptied origin: status %s, err %v", res.Status, res.Err)
	}
	if got := f.refs(); !maps.Equal(got, before) {
		t.Errorf("refs changed: %v, want %v", got, before)
	}

	f.s.AllowEmptyOrigin = true
	f.mustSync()
	if got := f.refs(); len(got) != 0 {
		t.Errorf("refs after an allowed empty sync: %v", got)
	}
}

// A force-push keeps the previous history reachable through the reflog, so
// git's garbage collection doesn't remove it.
func TestForcePushedHistoryIsKept(t *testing.T) {
	f := newFixture(t)
	f.mustSync()
	old := f.git(f.work, "rev-parse", "HEAD")

	f.git(f.work, "commit", "-q", "--amend", "--allow-empty", "-m", "rewritten")
	f.git(f.work, "push", "-q", "--force", "origin", "main")
	f.mustSync()

	f.git(f.mirror(), "gc", "-q", "--prune=now")
	if got := f.git(f.mirror(), "cat-file", "-t", old); got != "commit" {
		t.Errorf("the overwritten commit is gone after gc: %s", got)
	}
	if log := f.git(f.mirror(), "reflog", "show", "--format=%H", "refs/heads/main"); !strings.Contains(log, old) {
		t.Errorf("reflog of main lacks %s:\n%s", old, log)
	}
}

func TestRunRecordsStateAndSkipsDownHosts(t *testing.T) {
	f := newFixture(t)
	f.s.Concurrency = 1

	down1, _ := repo.Parse("git@kauri-test.invalid:acme/one.git")
	down2, _ := repo.Parse("git@kauri-test.invalid:acme/two.git")
	gone, _ := repo.Parse("file://" + filepath.Join(t.TempDir(), "gone.git"))
	repos := []repo.Repo{f.repo, down1, down2, gone}

	var started, finished []string
	results := f.s.Run(context.Background(), repos, RunOptions{
		Scheduled: true,
		OnStart:   func(r repo.Repo) { started = append(started, r.Key()) },
		OnResult:  func(r Result) { finished = append(finished, r.Repo.Key()) },
	})
	if len(results) != 4 || len(finished) != 4 {
		t.Fatalf("got %d results, %d callbacks", len(results), len(finished))
	}
	if len(started) != 3 {
		t.Errorf("OnStart called for %v, want 3 (skipped repo excluded)", started)
	}

	want := []struct {
		status  state.Status
		skipped bool
	}{
		{state.StatusOK, false},
		{state.StatusUnreachable, false},
		{state.StatusUnreachable, true},
		{state.StatusFailing, false},
	}
	for i, w := range want {
		r := results[i]
		if r.Repo.Key() != repos[i].Key() || r.Status != w.status || r.Skipped != w.skipped {
			t.Errorf("result %d (%s): status=%s skipped=%v err=%v", i, r.Repo.Key(), r.Status, r.Skipped, r.Err)
		}
	}

	st, err := state.Load(f.s.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.LastRun == nil || !st.LastRun.Scheduled || st.LastRun.Finished.IsZero() {
		t.Errorf("last run = %+v", st.LastRun)
	}
	if st.LastRun.Offline {
		t.Error("run with a reachable repo recorded as offline")
	}
	if !st.LastScheduled.Equal(st.LastRun.Started) {
		t.Errorf("last scheduled = %v, want %v", st.LastScheduled, st.LastRun.Started)
	}
	if len(st.InProgress) != 0 {
		t.Errorf("in progress after run = %v", st.InProgress)
	}
	ok := st.Repos[f.repo.Key()]
	if ok == nil || ok.Status != state.StatusOK || ok.LastSuccess.IsZero() || ok.DefaultBranch != "main" {
		t.Errorf("state of ok repo = %+v", ok)
	}
	bad := st.Repos[gone.Key()]
	if bad == nil || bad.Status != state.StatusFailing || bad.ConsecutiveFailures != 1 || bad.LastError == "" {
		t.Errorf("state of failing repo = %+v", bad)
	}

	// Recovery resets the failure count.
	f.s.Run(context.Background(), []repo.Repo{gone}, RunOptions{})
	st, _ = state.Load(f.s.StatePath)
	if st.Repos[gone.Key()].ConsecutiveFailures != 2 {
		t.Errorf("failures = %d, want 2", st.Repos[gone.Key()].ConsecutiveFailures)
	}
}

func TestRunRecordsOffline(t *testing.T) {
	f := newFixture(t)
	down, _ := repo.Parse("git@kauri-test.invalid:acme/one.git")
	f.s.Run(context.Background(), []repo.Repo{down}, RunOptions{Scheduled: true})
	st, _ := state.Load(f.s.StatePath)
	if st.LastRun == nil || !st.LastRun.Offline {
		t.Errorf("last run = %+v, want offline", st.LastRun)
	}
}

func TestRunCancelled(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results := f.s.Run(ctx, []repo.Repo{f.repo}, RunOptions{})
	if len(results) != 0 {
		t.Errorf("cancelled run returned %v", results)
	}
	st, _ := state.Load(f.s.StatePath)
	if _, ok := st.Repos[f.repo.Key()]; ok {
		t.Error("cancelled run recorded a result")
	}
}

func TestSHA256Origin(t *testing.T) {
	f := newFixtureFormat(t, "sha256", true)
	res := f.mustSync()
	if len(res.HeadCommit) != 64 {
		t.Errorf("head commit %q is not a SHA-256 id", res.HeadCommit)
	}
	if got := f.git(f.mirror(), "rev-parse", "--show-object-format"); got != "sha256" {
		t.Errorf("mirror object format = %s", got)
	}
	f.commit("second")
	f.git(f.work, "push", "-q", "origin", "main")
	f.mustSync()
}

func TestEmptyOriginThenSHA256Content(t *testing.T) {
	f := newFixtureFormat(t, "sha256", false)
	res := f.mustSync()
	if res.HeadCommit != "" || len(f.refs()) != 0 {
		t.Fatalf("empty origin gave %+v, refs %v", res, f.refs())
	}

	// Now the origin gets its first commit. The empty mirror's format was a
	// guess; the sync must recover rather than fail on mismatched algorithms.
	head := f.commit("first")
	f.git(f.work, "push", "-q", "origin", "main")
	res = f.mustSync()
	if res.HeadCommit != head {
		t.Errorf("head = %s, want %s", res.HeadCommit, head)
	}
	if got := f.git(f.mirror(), "rev-parse", "--show-object-format"); got != "sha256" {
		t.Errorf("mirror object format = %s", got)
	}
}

func TestObjectFormat(t *testing.T) {
	sha1 := "ref: refs/heads/main\tHEAD\n3f2a1c9e0000000000000000000000000000abcd\tHEAD\n"
	sha256 := "ref: refs/heads/main\tHEAD\n382a30f00b794fab5a8e1b3f2023bda5365a8db62b101e1a508b65a7727f4323\tHEAD\n"
	for out, want := range map[string]string{sha1: "sha1", sha256: "sha256", "": ""} {
		if got := objectFormat(out); got != want {
			t.Errorf("objectFormat(%q) = %q, want %q", out, got, want)
		}
	}
}

func TestParseSymref(t *testing.T) {
	out := "ref: refs/heads/main\tHEAD\n3f2a1c9e\tHEAD\n"
	if got := parseSymref(out); got != "main" {
		t.Errorf("parseSymref = %q", got)
	}
	if got := parseSymref(""); got != "" {
		t.Errorf("parseSymref(empty) = %q", got)
	}
}
