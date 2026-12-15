package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
	"github.com/Majik-Forest-Works/kauri/internal/state"
)

func TestUsage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mirrors")
	a, _ := repo.Parse("git@github.com:acme/shop.git")
	b, _ := repo.Parse("git@github.com:acme/missing.git")
	os.MkdirAll(filepath.Join(a.MirrorPath(root), "objects"), 0o755)
	os.WriteFile(filepath.Join(a.MirrorPath(root), "objects", "pack"), make([]byte, 100_000), 0o644)
	// Files outside configured mirrors don't count.
	os.WriteFile(filepath.Join(root, "stray"), make([]byte, 50_000), 0o644)

	e := &Env{Config: config.Default(), Root: root, Repos: []repo.Repo{a, b}}
	u, err := (&Service{}).Usage(e)
	if err != nil {
		t.Fatal(err)
	}
	if u.Repos[a.Key()] < 100_000 || u.Repos[b.Key()] != 0 {
		t.Errorf("per-repo usage = %v", u.Repos)
	}
	if u.Total != u.Repos[a.Key()] || u.Total > 150_000 {
		t.Errorf("total = %d", u.Total)
	}
	if u.Free == 0 {
		t.Error("free space not measured")
	}

	// A root that doesn't exist yet still reports free space.
	e.Root = filepath.Join(root, "not", "yet")
	if u, err := (&Service{}).Usage(e); err != nil || u.Free == 0 || u.Total != 0 {
		t.Errorf("missing root: %+v, %v", u, err)
	}
}

func TestScheduledDue(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	svc := &Service{ConfigDir: dir, LogDir: dir, Now: func() time.Time { return now }}
	e := &Env{Config: config.Default()} // interval 1h

	if !svc.ScheduledDue(e) {
		t.Error("not due without any scheduled sync")
	}
	for ago, want := range map[time.Duration]bool{
		5 * time.Minute:   false,
		55 * time.Minute:  false,
		58 * time.Minute:  true, // within half a check period of the hour
		2 * time.Hour:     true,
		-10 * time.Minute: true, // clock set back
	} {
		state.Update(svc.StatePath(), func(s *state.State) { s.LastScheduled = now.Add(-ago) })
		if got := svc.ScheduledDue(e); got != want {
			t.Errorf("last scheduled sync %v ago: due = %v, want %v", ago, got, want)
		}
	}
}

func TestScheduledDueRetriesSoonerWhenOffline(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	svc := &Service{ConfigDir: dir, LogDir: dir, Now: func() time.Time { return now }}
	e := &Env{Config: config.Default()} // interval 1h

	for _, tt := range []struct {
		ago     time.Duration
		offline bool
		want    bool
	}{
		{5 * time.Minute, true, false},
		{15 * time.Minute, true, true},
		{15 * time.Minute, false, false},
	} {
		state.Update(svc.StatePath(), func(s *state.State) {
			s.LastScheduled = now.Add(-tt.ago)
			s.LastRun = &state.Run{Started: s.LastScheduled, Scheduled: true, Offline: tt.offline}
		})
		if got := svc.ScheduledDue(e); got != tt.want {
			t.Errorf("%v ago, offline %v: due = %v, want %v", tt.ago, tt.offline, got, tt.want)
		}
	}
}
