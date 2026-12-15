// Package config loads, validates and saves Kauri's config file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Majik-Forest-Works/kauri/internal/fileutil"
	"github.com/Majik-Forest-Works/kauri/internal/repo"
)

// Defaults and limits.
const (
	DefaultRoot        = "~/kauri"
	DefaultInterval    = time.Hour
	DefaultConcurrency = 4
	DefaultTimeout     = 10 * time.Minute
	DefaultStaleAfter  = 24 * time.Hour

	MinInterval    = 5 * time.Minute
	MinTimeout     = 10 * time.Second
	MaxConcurrency = 16
)

// FileName is the config file's name inside the config directory.
const FileName = "config.toml"

// Dir returns Kauri's config directory: $KAURI_CONFIG_DIR if set, otherwise
// $XDG_CONFIG_HOME/kauri, otherwise ~/.config/kauri.
func Dir() (string, error) {
	if d := os.Getenv("KAURI_CONFIG_DIR"); d != "" {
		return filepath.Abs(d)
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "kauri"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "kauri"), nil
}

// Duration is a time.Duration written as a string such as "1h" or "30m".
type Duration time.Duration

func (d Duration) MarshalText() ([]byte, error) { return []byte(FormatDuration(time.Duration(d))), nil }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return fmt.Errorf("invalid duration %q (use e.g. 30m, 1h, 1h30m)", b)
	}
	*d = Duration(v)
	return nil
}

// FormatDuration formats d without zero minute and second parts: 1h, 1h30m, 10m.
func FormatDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// Entry is one repository in the config file.
type Entry struct {
	URL string `toml:"url"`
}

// Config is the contents of config.toml.
type Config struct {
	Root        string   `toml:"root"`
	Interval    Duration `toml:"interval"`
	Concurrency int      `toml:"concurrency"`
	Timeout     Duration `toml:"timeout"`
	StaleAfter  Duration `toml:"stale_after"`
	Repo        []Entry  `toml:"repo,omitempty"`
}

// Default returns a config with default settings and no repositories.
func Default() *Config {
	return &Config{
		Root:        DefaultRoot,
		Interval:    Duration(DefaultInterval),
		Concurrency: DefaultConcurrency,
		Timeout:     Duration(DefaultTimeout),
		StaleAfter:  Duration(DefaultStaleAfter),
	}
}

// Parse decodes and validates a config file. Settings that are missing keep
// their defaults; unknown keys are an error so that typos don't go unnoticed.
func Parse(data []byte) (*Config, error) {
	c := Default()
	md, err := toml.Decode(string(data), c)
	if err != nil {
		return nil, err
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown setting(s): %s", strings.Join(keys, ", "))
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Load reads the config file at path. A missing file gives the default config.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Update loads the config at path, applies fn and saves the result, holding a
// lock so that concurrent updates are not lost. Nothing is saved if fn fails
// or the result is invalid.
func Update(path string, fn func(*Config) error) error {
	return fileutil.Update(path, 0o600, func(old []byte) ([]byte, error) {
		c := Default()
		if old != nil {
			var err error
			if c, err = Parse(old); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
		}
		if err := fn(c); err != nil {
			return nil, err
		}
		if err := c.Validate(); err != nil {
			return nil, err
		}
		return c.Marshal()
	})
}

// Marshal encodes the config as TOML.
func (c *Config) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# Kauri configuration. Edit by hand or with `kauri config set`.\n\n")
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Validate checks settings and repository entries.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Root) == "" {
		return errors.New("root must not be empty")
	}
	if _, err := c.RootPath(); err != nil {
		return err
	}
	if time.Duration(c.Interval) < MinInterval {
		return fmt.Errorf("interval must be at least %s", FormatDuration(MinInterval))
	}
	if c.Concurrency < 1 || c.Concurrency > MaxConcurrency {
		return fmt.Errorf("concurrency must be between 1 and %d", MaxConcurrency)
	}
	if time.Duration(c.Timeout) < MinTimeout {
		return fmt.Errorf("timeout must be at least %s", FormatDuration(MinTimeout))
	}
	if c.StaleAfter <= 0 {
		return errors.New("stale_after must be positive")
	}
	_, err := c.Repos()
	return err
}

// RootPath is the mirror root with ~ expanded. It is always absolute.
func (c *Config) RootPath() (string, error) {
	return ExpandPath(c.Root)
}

// ExpandPath expands a leading ~ and requires the result to be absolute.
func ExpandPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("root %q must be an absolute path or start with ~/", p)
	}
	return filepath.Clean(p), nil
}

// Repos parses the configured repositories. Keys are compared without regard
// to case, because macOS file systems usually are case-insensitive.
func (c *Config) Repos() ([]repo.Repo, error) {
	repos := make([]repo.Repo, 0, len(c.Repo))
	seen := map[string]string{}
	for _, e := range c.Repo {
		r, err := repo.Parse(e.URL)
		if err != nil {
			return nil, err
		}
		k := strings.ToLower(r.Key())
		if prev, ok := seen[k]; ok {
			return nil, fmt.Errorf("repositories %q and %q both map to %s", prev, e.URL, r.Key())
		}
		seen[k] = e.URL
		repos = append(repos, r)
	}
	return repos, nil
}

// Add adds a repository, refusing duplicates.
func (c *Config) Add(r repo.Repo) error {
	existing, err := c.Repos()
	if err != nil {
		return err
	}
	for _, e := range existing {
		if strings.EqualFold(e.Key(), r.Key()) {
			return fmt.Errorf("%s is already added", e.Key())
		}
	}
	c.Repo = append(c.Repo, Entry{URL: r.URL})
	return nil
}

// Remove removes the repository with the given key and reports whether it was there.
func (c *Config) Remove(key string) bool {
	for i, e := range c.Repo {
		if r, err := repo.Parse(e.URL); err == nil && strings.EqualFold(r.Key(), key) {
			c.Repo = append(c.Repo[:i], c.Repo[i+1:]...)
			return true
		}
	}
	return false
}

// Keys are the settings that Get and Set understand.
var Keys = []string{"root", "interval", "concurrency", "timeout", "stale_after"}

// Get returns a setting as text.
func (c *Config) Get(key string) (string, error) {
	switch key {
	case "root":
		return c.Root, nil
	case "interval":
		return FormatDuration(time.Duration(c.Interval)), nil
	case "concurrency":
		return strconv.Itoa(c.Concurrency), nil
	case "timeout":
		return FormatDuration(time.Duration(c.Timeout)), nil
	case "stale_after":
		return FormatDuration(time.Duration(c.StaleAfter)), nil
	}
	return "", unknownKey(key)
}

// Set changes a setting from text and validates the result.
func (c *Config) Set(key, value string) error {
	next := *c
	value = strings.TrimSpace(value)
	switch key {
	case "root":
		if value != "~" && !strings.HasPrefix(value, "~/") && !filepath.IsAbs(value) {
			abs, err := filepath.Abs(value)
			if err != nil {
				return err
			}
			value = abs
		}
		next.Root = value
	case "interval", "timeout", "stale_after":
		var d Duration
		if err := d.UnmarshalText([]byte(value)); err != nil {
			return err
		}
		switch key {
		case "interval":
			next.Interval = d
		case "timeout":
			next.Timeout = d
		default:
			next.StaleAfter = d
		}
	case "concurrency":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("concurrency must be a whole number, got %q", value)
		}
		next.Concurrency = n
	default:
		return unknownKey(key)
	}
	if err := next.Validate(); err != nil {
		return err
	}
	*c = next
	return nil
}

func unknownKey(key string) error {
	keys := append([]string(nil), Keys...)
	sort.Strings(keys)
	return fmt.Errorf("unknown setting %q (settings: %s)", key, strings.Join(keys, ", "))
}
