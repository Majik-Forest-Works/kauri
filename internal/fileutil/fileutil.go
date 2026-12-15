// Package fileutil has helpers for safely writing Kauri's config and state files.
package fileutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Majik-Forest-Works/kauri/internal/lock"
)

// WriteAtomic writes data to path via a temporary file in the same directory
// and a rename, so readers see either the old or the new file, never a mix.
func WriteAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Update performs a read-modify-write of path while holding the lock at
// path+".lock", so concurrent updates from several processes are not lost.
// fn receives nil when the file does not exist yet.
func Update(path string, perm fs.FileMode, fn func(old []byte) ([]byte, error)) error {
	l, err := lock.Acquire(path + ".lock")
	if err != nil {
		return err
	}
	defer l.Release()

	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := fn(old)
	if err != nil {
		return err
	}
	return WriteAtomic(path, data, perm)
}
