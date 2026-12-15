// Package logging writes Kauri's log file, ~/Library/Logs/kauri/kauri.log.
package logging

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// File names inside the log directory.
const (
	FileName       = "kauri.log"
	LaunchdLogName = "launchd.log" // the job's stdout and stderr
)

// MaxSize is the size at which the log is rotated, keeping one previous file.
const MaxSize = 5 << 20

// RotatedMaxAge is how long a rotated log is kept after its last entry.
const RotatedMaxAge = 90 * 24 * time.Hour

// Dir returns the log directory: $KAURI_LOG_DIR if set, else ~/Library/Logs/kauri.
func Dir() (string, error) {
	if d := os.Getenv("KAURI_LOG_DIR"); d != "" {
		return filepath.Abs(d)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Logs", "kauri"), nil
}

// Open opens the log in dir for appending, first rotating it to kauri.log.1
// if it has grown past MaxSize, and deleting a rotated log whose last entry is
// older than RotatedMaxAge. Most of Kauri's runs are short, so checking once
// per run is enough; a long-running interactive view follows a rotation done
// by another run. Close the returned closer when done.
func Open(dir string) (*slog.Logger, io.Closer, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, FileName)
	if info, err := os.Stat(path); err == nil && info.Size() >= MaxSize {
		os.Rename(path, path+".1")
	}
	// Renaming keeps the modification time, so it is the time of the rotated
	// file's last entry.
	if info, err := os.Stat(path + ".1"); err == nil && time.Since(info.ModTime()) > RotatedMaxAge {
		os.Remove(path + ".1")
	}
	w := &file{path: path}
	if err := w.open(); err != nil {
		return nil, nil, err
	}
	logger := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
	return logger.With("pid", os.Getpid()), w, nil
}

// file appends to the log at path, reopening it when another process has
// rotated it away, so that entries keep going to kauri.log.
type file struct {
	path string
	mu   sync.Mutex
	f    *os.File
}

func (w *file) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	w.f = f
	return nil
}

func (w *file) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if cur, err := os.Stat(w.path); err != nil || !sameFile(w.f, cur) {
		old := w.f
		if err := w.open(); err == nil {
			old.Close()
		} else {
			w.f = old // keep writing where we can
		}
	}
	return w.f.Write(p)
}

func sameFile(f *os.File, info os.FileInfo) bool {
	mine, err := f.Stat()
	return err == nil && os.SameFile(mine, info)
}

func (w *file) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// Discard is a logger that drops everything.
func Discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
