package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Majik-Forest-Works/kauri/internal/repo"
)

func TestParseDefaultsAndOverrides(t *testing.T) {
	c, err := Parse([]byte(`
interval = "30m"

[[repo]]
url = "git@github.com:acme/shop.git"
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Root != DefaultRoot || c.Concurrency != DefaultConcurrency {
		t.Errorf("defaults not kept: %+v", c)
	}
	if time.Duration(c.Interval) != 30*time.Minute {
		t.Errorf("interval = %v", time.Duration(c.Interval))
	}
	repos, err := c.Repos()
	if err != nil || len(repos) != 1 || repos[0].Key() != "github.com/acme/shop" {
		t.Errorf("repos = %v, %v", repos, err)
	}
}

func TestParseErrors(t *testing.T) {
	bad := map[string]string{
		"unknown key":   `intervall = "1h"`,
		"bad duration":  `interval = "hourly"`,
		"too frequent":  `interval = "1m"`,
		"concurrency":   `concurrency = 0`,
		"short timeout": `timeout = "1s"`,
		"relative root": `root = "mirrors"`,
		"bad url":       "[[repo]]\nurl = \"shop\"",
		"duplicate":     "[[repo]]\nurl = \"git@github.com:acme/shop.git\"\n[[repo]]\nurl = \"https://github.com/Acme/Shop\"",
	}
	for name, data := range bad {
		if _, err := Parse([]byte(data)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	c := Default()
	r, _ := repo.Parse("git@gitlab.client.com:team/app.git")
	if err := c.Add(r); err != nil {
		t.Fatal(err)
	}
	if err := c.Set("interval", "90m"); err != nil {
		t.Fatal(err)
	}
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`interval = "1h30m"`, `stale_after = "24h"`, `url = "git@gitlab.client.com:team/app.git"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("marshalled config lacks %s:\n%s", want, data)
		}
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("parse marshalled config: %v\n%s", err, data)
	}
	if back.Interval != c.Interval || len(back.Repo) != 1 {
		t.Errorf("round trip mismatch: %+v", back)
	}
}

func TestLoadMissingAndUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Root != DefaultRoot {
		t.Errorf("missing file did not give defaults")
	}

	r, _ := repo.Parse("git@github.com:acme/shop.git")
	if err := Update(path, func(c *Config) error { return c.Add(r) }); err != nil {
		t.Fatal(err)
	}
	if err := Update(path, func(c *Config) error { return c.Add(r) }); err == nil {
		t.Error("adding a duplicate should fail")
	}
	if err := Update(path, func(c *Config) error { return c.Set("concurrency", "99") }); err == nil {
		t.Error("invalid setting should fail")
	}

	c, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Repo) != 1 || c.Concurrency != DefaultConcurrency {
		t.Errorf("unexpected config after updates: %+v", c)
	}
	if !c.Remove("GitHub.com/acme/shop") || len(c.Repo) != 0 {
		t.Error("Remove did not remove the repo")
	}
}

func TestSetAndGet(t *testing.T) {
	c := Default()
	for key, value := range map[string]string{
		"root": "~/mirrors", "interval": "2h", "concurrency": "2", "timeout": "5m", "stale_after": "72h",
	} {
		if err := c.Set(key, value); err != nil {
			t.Errorf("Set(%s, %s): %v", key, value, err)
		}
		if got, _ := c.Get(key); got != value {
			t.Errorf("Get(%s) = %q, want %q", key, got, value)
		}
	}
	if err := c.Set("nope", "1"); err == nil {
		t.Error("unknown key accepted")
	}
	if err := c.Set("interval", "1m"); err == nil {
		t.Error("too-short interval accepted")
	}
	if got, _ := c.Get("interval"); got != "2h" {
		t.Errorf("failed Set changed the config: interval = %s", got)
	}

	if err := c.Set("root", "relative/dir"); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(c.Root) {
		t.Errorf("relative root not made absolute: %s", c.Root)
	}
}

func TestRootPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	c := Default()
	got, err := c.RootPath()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(home, "kauri") {
		t.Errorf("RootPath = %s", got)
	}
}

func TestDir(t *testing.T) {
	t.Setenv("KAURI_CONFIG_DIR", "/tmp/kauri-test")
	if d, _ := Dir(); d != "/tmp/kauri-test" {
		t.Errorf("Dir with KAURI_CONFIG_DIR = %s", d)
	}
	t.Setenv("KAURI_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
	if d, _ := Dir(); d != "/tmp/xdg/kauri" {
		t.Errorf("Dir with XDG_CONFIG_HOME = %s", d)
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Hour:                   "1h",
		90 * time.Minute:            "1h30m",
		10 * time.Minute:            "10m",
		30 * time.Second:            "30s",
		24 * time.Hour:              "24h",
		time.Hour + 5*time.Second:   "1h0m5s",
		2*time.Minute + time.Second: "2m1s",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %s, want %s", d, got, want)
		}
	}
}
