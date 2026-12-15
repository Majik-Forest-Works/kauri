// Package state stores the outcome of syncs in state.json and derives each
// repository's status from it.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/fileutil"
)

// FileName is the state file's name inside the config directory.
const FileName = "state.json"

const currentVersion = 1

// Status is the stored outcome of a repository's last sync.
type Status string

const (
	StatusNew         Status = "new"         // never synced
	StatusOK          Status = "ok"          // last sync succeeded
	StatusUnreachable Status = "unreachable" // last sync failed on the network
	StatusFailing     Status = "failing"     // last sync failed for another reason
)

// Run describes the most recent sync run.
type Run struct {
	Started   time.Time `json:"started"`
	Finished  time.Time `json:"finished,omitzero"`
	Scheduled bool      `json:"scheduled"`
	// Offline is set when every repository attempted was unreachable, as when
	// a sync starts before the network is up after waking.
	Offline bool `json:"offline,omitempty"`
}

// Repo is the stored state of one repository.
type Repo struct {
	Status              Status    `json:"status"`
	LastAttempt         time.Time `json:"last_attempt,omitzero"`
	LastSuccess         time.Time `json:"last_success,omitzero"`
	LastError           string    `json:"last_error,omitempty"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	DefaultBranch       string    `json:"default_branch,omitempty"`
	HeadCommit          string    `json:"head_commit,omitempty"`
	HeadCommitTime      time.Time `json:"head_commit_time,omitzero"`
}

// State is the contents of state.json.
type State struct {
	Version int  `json:"version"`
	LastRun *Run `json:"last_run,omitempty"`
	// LastScheduled is when the last run started by launchd began.
	LastScheduled time.Time        `json:"last_scheduled,omitzero"`
	Repos         map[string]*Repo `json:"repos"`
	InProgress    []string         `json:"in_progress,omitempty"`
}

func empty() *State {
	return &State{Version: currentVersion, Repos: map[string]*Repo{}}
}

func parse(data []byte) (*State, error) {
	s := empty()
	if data == nil {
		return s, nil
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	if s.Version > currentVersion {
		return nil, fmt.Errorf("state file version %d is newer than this Kauri supports", s.Version)
	}
	if s.Repos == nil {
		s.Repos = map[string]*Repo{}
	}
	return s, nil
}

// Load reads the state file. A missing file gives an empty state.
func Load(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	s, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Update applies fn to the state on disk and saves it, holding a lock so that
// concurrent updates from the CLI, TUI and scheduled syncs are not lost.
func Update(path string, fn func(*State)) error {
	return fileutil.Update(path, 0o600, func(old []byte) ([]byte, error) {
		s, err := parse(old)
		if err != nil {
			// A corrupt state file only loses history; start again rather than
			// blocking every sync.
			s = empty()
		}
		fn(s)
		s.Version = currentVersion
		data, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(data, '\n'), nil
	})
}

// Repo returns the state for key, creating it if needed.
func (s *State) Repo(key string) *Repo {
	r, ok := s.Repos[key]
	if !ok {
		r = &Repo{Status: StatusNew}
		s.Repos[key] = r
	}
	return r
}

// SetInProgress marks key as being synced now, or not.
func (s *State) SetInProgress(key string, on bool) {
	i := slices.Index(s.InProgress, key)
	switch {
	case on && i < 0:
		s.InProgress = append(s.InProgress, key)
	case !on && i >= 0:
		s.InProgress = slices.Delete(s.InProgress, i, i+1)
	}
}

// Retain deletes the state of every repository not in keys.
func (s *State) Retain(keys []string) {
	for k := range s.Repos {
		if !slices.Contains(keys, k) {
			delete(s.Repos, k)
		}
	}
	s.InProgress = slices.DeleteFunc(s.InProgress, func(k string) bool { return !slices.Contains(keys, k) })
}

// View is a repository's state as shown to the user.
type View struct {
	Key string `json:"key"`
	// Status is the stored status, or "new". It deliberately takes the place
	// of the embedded Repo.Status, in Go code and in JSON alike.
	Status  Status `json:"status"`
	Stale   bool   `json:"stale"`
	Syncing bool   `json:"syncing"`
	Repo
}

// Text is the status in a word or two, e.g. "ok", "syncing" or "failing, stale".
func (v View) Text() string {
	if v.Syncing {
		return "syncing"
	}
	s := string(v.Status)
	if v.Stale {
		s += ", stale"
	}
	return s
}

// Healthy reports whether the repository needs no attention: its last sync
// succeeded, or only failed because the host could not be reached, and it is
// not stale.
func (v View) Healthy() bool {
	return (v.Status == StatusOK || v.Status == StatusUnreachable) && !v.Stale
}

// Derive builds the view of key. syncRunning must say whether a sync run
// actually holds the sync lock; without it, in-progress markers left by a
// crashed run are ignored.
func (s *State) Derive(key string, now time.Time, staleAfter time.Duration, syncRunning bool) View {
	v := View{Key: key, Status: StatusNew}
	if r, ok := s.Repos[key]; ok {
		v.Repo = *r
		v.Status = r.Status
		if v.Status == "" {
			v.Status = StatusNew
		}
	}
	v.Stale = v.Status != StatusNew && now.Sub(v.LastSuccess) > staleAfter
	v.Syncing = syncRunning && slices.Contains(s.InProgress, key)
	return v
}
