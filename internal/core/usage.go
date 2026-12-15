package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Usage is the disk space taken by the mirrors.
type Usage struct {
	Total int64            // bytes on disk for all configured mirrors
	Repos map[string]int64 // bytes on disk per repository key
	Free  uint64           // bytes available on the volume holding the root
}

// Usage measures the space the configured mirrors take on disk, counting
// allocated blocks as du does, and the space left on their volume.
func (s *Service) Usage(e *Env) (Usage, error) {
	u := Usage{Repos: map[string]int64{}}
	for _, r := range e.Repos {
		n, err := dirSize(r.MirrorPath(e.Root))
		if err != nil {
			return u, err
		}
		u.Repos[r.Key()] = n
		u.Total += n
	}

	// The root may not exist yet; measure the nearest folder that does.
	dir := e.Root
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err == nil {
		u.Free = st.Bavail * uint64(st.Bsize)
	}
	return u, nil
}

// dirSize sums the allocated size of the files under path. A missing path is 0.
func dirSize(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // missing mirror, or a file removed mid-walk by gc
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			total += st.Blocks * 512
		} else {
			total += info.Size()
		}
		return nil
	})
	return total, err
}
