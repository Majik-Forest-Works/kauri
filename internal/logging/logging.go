// Package logging writes Kauri's log file, ~/Library/Logs/kauri/kauri.log.
package logging

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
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
// older than RotatedMaxAge. Kauri's runs are short, so checking once per run
// is enough. Close the returned closer when done.
func Open(dir string) (*slog.Logger, io.Closer, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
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
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, err
	}
	logger := slog.New(slog.NewTextHandler(f, &slog.HandlerOptions{Level: slog.LevelInfo}))
	return logger.With("pid", os.Getpid()), f, nil
}

// Discard is a logger that drops everything.
func Discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
