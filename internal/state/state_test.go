package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUpdateAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	s, err := Load(path)
	if err != nil || len(s.Repos) != 0 {
		t.Fatalf("Load missing = %+v, %v", s, err)
	}

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	err = Update(path, func(s *State) {
		r := s.Repo("github.com/acme/shop")
		r.Status = StatusOK
		r.LastSuccess = now
		s.SetInProgress("github.com/acme/api", true)
		s.SetInProgress("github.com/acme/api", true)
	})
	if err != nil {
		t.Fatal(err)
	}

	s, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Repos["github.com/acme/shop"]; got == nil || !got.LastSuccess.Equal(now) {
		t.Errorf("repo state not saved: %+v", got)
	}
	if len(s.InProgress) != 1 {
		t.Errorf("InProgress = %v", s.InProgress)
	}
	s.SetInProgress("github.com/acme/api", false)
	if len(s.InProgress) != 0 {
		t.Errorf("InProgress after removal = %v", s.InProgress)
	}
}

func TestUpdateRecoversFromCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	os.WriteFile(path, []byte("{not json"), 0o644)
	if _, err := Load(path); err == nil {
		t.Error("Load of corrupt file should fail")
	}
	if err := Update(path, func(s *State) { s.Repo("x/y").Status = StatusOK }); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Errorf("state still unreadable after update: %v", err)
	}
}

func TestRetain(t *testing.T) {
	s := empty()
	s.Repo("a/one")
	s.Repo("a/two")
	s.SetInProgress("a/two", true)
	s.Retain([]string{"a/one"})
	if len(s.Repos) != 1 || s.Repos["a/one"] == nil || len(s.InProgress) != 0 {
		t.Errorf("Retain left %+v", s)
	}
}

func TestDerive(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	s := empty()
	s.Repos["ok"] = &Repo{Status: StatusOK, LastSuccess: now.Add(-time.Hour)}
	s.Repos["old"] = &Repo{Status: StatusOK, LastSuccess: now.Add(-25 * time.Hour)}
	s.Repos["offline"] = &Repo{Status: StatusUnreachable, LastSuccess: now.Add(-2 * time.Hour)}
	s.Repos["broken"] = &Repo{Status: StatusFailing, LastSuccess: now.Add(-time.Hour)}
	s.Repos["never"] = &Repo{Status: StatusFailing}
	s.InProgress = []string{"ok"}

	tests := []struct {
		key            string
		status         Status
		stale, healthy bool
	}{
		{"ok", StatusOK, false, true},
		{"old", StatusOK, true, false},
		{"offline", StatusUnreachable, false, true},
		{"broken", StatusFailing, false, false},
		{"never", StatusFailing, true, false},
		{"missing", StatusNew, false, false},
	}
	for _, tt := range tests {
		v := s.Derive(tt.key, now, day, false)
		if v.Status != tt.status || v.Stale != tt.stale || v.Healthy() != tt.healthy {
			t.Errorf("%s: got status=%s stale=%v healthy=%v", tt.key, v.Status, v.Stale, v.Healthy())
		}
	}

	if s.Derive("ok", now, day, false).Syncing {
		t.Error("in-progress marker trusted without a running sync")
	}
	if !s.Derive("ok", now, day, true).Syncing {
		t.Error("in-progress marker ignored during a running sync")
	}
}
