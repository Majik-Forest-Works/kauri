package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenAppendsAndRotates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	path := filepath.Join(dir, FileName)

	log, c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("first", "repo", "github.com/acme/shop")
	c.Close()
	log, c, _ = Open(dir)
	log.Info("second")
	c.Close()

	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "repo=github.com/acme/shop") || !strings.Contains(string(data), "msg=second") {
		t.Errorf("log content:\n%s", data)
	}

	// Grow it past the limit; the next Open rotates it.
	os.WriteFile(path, make([]byte, MaxSize), 0o644)
	log, c, _ = Open(dir)
	log.Info("after rotation")
	c.Close()

	old, err := os.Stat(path + ".1")
	if err != nil || old.Size() != MaxSize {
		t.Errorf("rotated file: %v, %v", old, err)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "after rotation") || len(data) > 1000 {
		t.Errorf("new log has %d bytes", len(data))
	}
}

func TestOldRotatedLogIsDeleted(t *testing.T) {
	dir := t.TempDir()
	rotated := filepath.Join(dir, FileName+".1")

	os.WriteFile(rotated, []byte("recent"), 0o644)
	recent := time.Now().Add(-89 * 24 * time.Hour)
	os.Chtimes(rotated, recent, recent)
	_, c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if _, err := os.Stat(rotated); err != nil {
		t.Error("rotated log younger than 90 days was deleted")
	}

	old := time.Now().Add(-91 * 24 * time.Hour)
	os.Chtimes(rotated, old, old)
	_, c, _ = Open(dir)
	c.Close()
	if _, err := os.Stat(rotated); !os.IsNotExist(err) {
		t.Error("rotated log older than 90 days was kept")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Error("current log missing")
	}
}

func TestDir(t *testing.T) {
	t.Setenv("KAURI_LOG_DIR", "/tmp/kauri-logs")
	if d, _ := Dir(); d != "/tmp/kauri-logs" {
		t.Errorf("Dir = %s", d)
	}
}

// A long-running process keeps logging to kauri.log after another process
// has rotated it.
func TestFollowsRotationByAnotherProcess(t *testing.T) {
	dir := t.TempDir()
	logger, closer, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	logger.Info("before")
	path := filepath.Join(dir, FileName)
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	logger.Info("after")

	cur, _ := os.ReadFile(path)
	old, _ := os.ReadFile(path + ".1")
	if !strings.Contains(string(cur), "msg=after") || strings.Contains(string(old), "msg=after") {
		t.Errorf("kauri.log = %q, kauri.log.1 = %q", cur, old)
	}
}
