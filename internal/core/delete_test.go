package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDeletable(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "mirrors")
	mirror := filepath.Join(root, "host", "acme", "shop.git")
	if out, err := exec.Command("git", "init", "--bare", "-q", mirror).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	plain := filepath.Join(root, "host", "notes")
	os.MkdirAll(plain, 0o755)
	outside := filepath.Join(filepath.Dir(root), "elsewhere.git")
	exec.Command("git", "init", "--bare", "-q", outside).Run()

	for _, tt := range []struct {
		path, wantErr string
	}{
		{mirror, ""},
		{filepath.Join(root, "host", "gone.git"), ""}, // nothing to delete
		{plain, "not a bare git repository"},
		{outside, "not inside"},
		{root, "not inside"},
		{filepath.Join(root, "..", "elsewhere.git"), "not inside"},
	} {
		err := checkDeletable(ctx, root, tt.path)
		if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
			t.Errorf("checkDeletable(%s) = %v, want %q", tt.path, err, tt.wantErr)
		}
	}

	if err := deleteMirror(ctx, root, mirror); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "host", "acme")); !os.IsNotExist(err) {
		t.Error("the emptied parent directory was kept")
	}
	if _, err := os.Stat(plain); err != nil {
		t.Error("a sibling directory was removed")
	}
	if _, err := os.Stat(root); err != nil {
		t.Error("the root was removed")
	}
}
