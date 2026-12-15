package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Majik-Forest-Works/kauri/internal/config"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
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
