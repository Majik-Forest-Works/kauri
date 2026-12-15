package repo

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		url, key string
	}{
		{"git@github.com:acme/shop.git", "github.com/acme/shop"},
		{"git@github.com:acme/shop", "github.com/acme/shop"},
		{"git@GitHub.com:Acme/Shop.git", "github.com/Acme/Shop"},
		{"github.com:acme/shop.git", "github.com/acme/shop"},
		{"git@gitlab.client.com:team/sub/app.git", "gitlab.client.com/team/sub/app"},
		{"git@host:/srv/git/app.git", "host/srv/git/app"},
		{"ssh://git@gitlab.client.com:2222/team/app.git", "gitlab.client.com/team/app"},
		{"ssh://gitlab.client.com/team/app.git/", "gitlab.client.com/team/app"},
		{"git+ssh://git@github.com/acme/shop.git", "github.com/acme/shop"},
		{"https://github.com/acme/shop.git", "github.com/acme/shop"},
		{"http://git.internal:8080/team/app.git", "git.internal/team/app"},
		{"git://example.org/project.git", "example.org/project"},
		{"ssh://git@[::1]:2222/team/app.git", "::1/team/app"},
		{"git@github.com:acme/shop.github.io.git", "github.com/acme/shop.github.io"},
		{"file:///tmp/origins/shop.git", "local/tmp/origins/shop"},
		{"  git@github.com:acme/shop.git  ", "github.com/acme/shop"},
	}
	for _, tt := range tests {
		r, err := Parse(tt.url)
		if err != nil {
			t.Errorf("Parse(%q): unexpected error: %v", tt.url, err)
			continue
		}
		if r.Key() != tt.key {
			t.Errorf("Parse(%q).Key() = %q, want %q", tt.url, r.Key(), tt.key)
		}
		if r.URL != strings.TrimSpace(tt.url) {
			t.Errorf("Parse(%q).URL = %q", tt.url, r.URL)
		}
	}
}

func TestParseErrors(t *testing.T) {
	bad := []string{
		"",
		"shop",
		"/local/path/repo.git",
		"./repo",
		"ftp://example.com/repo.git",
		"https://github.com/",
		"git@github.com:",
		"git@github.com:acme/../shop.git",
		"git@github.com:~user/shop.git",
		"file://otherhost/repo.git",
		"https://github.com/acme//shop.git",
		// Things git could run or read as options.
		"--upload-pack=touch /tmp/pwned;:x",
		"-oProxyCommand=evil:x",
		"ext::sh -c touch% /tmp/pwned:x",
		"fd::17:x",
		"ssh://-oProxyCommand=evil/x.git",
		"git@-oProxyCommand=evil:x",
		// Hosts and paths that would escape or confuse the mirror layout.
		"..:foo",
		".:foo",
		".hidden:foo",
		"host:acme/shop.git/inner.git",
		"host:acme/sh*p",
		"host:acme/sh[o]p",
		"host:acme/sh?p",
		`host\x:acme/shop`,
		"git@github.com:acme/shop\n.git",
		// Credentials, which would be stored and logged.
		"https://user:token@gitlab.com/group/app.git",
		"https://ghp_secret@github.com/acme/shop.git",
		"ssh://git:password@example.com/app.git",
	}
	for _, u := range bad {
		if r, err := Parse(u); err == nil {
			t.Errorf("Parse(%q) = %+v, want error", u, r)
		}
	}
}

func TestMirrorPath(t *testing.T) {
	r, err := Parse("git@gitlab.client.com:team/sub/app.git")
	if err != nil {
		t.Fatal(err)
	}
	got := r.MirrorPath("/Users/me/kauri")
	want := filepath.Join("/Users/me/kauri", "gitlab.client.com", "team", "sub", "app.git")
	if got != want {
		t.Errorf("MirrorPath = %q, want %q", got, want)
	}
}

func TestFind(t *testing.T) {
	var repos []Repo
	for _, u := range []string{
		"git@github.com:acme/shop.git",
		"git@github.com:acme/api.git",
		"git@gitlab.com:other/api.git",
		"git@gitlab.com:other/shop-admin.git",
	} {
		r, err := Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		repos = append(repos, r)
	}

	found := map[string]string{
		"shop":                 "github.com/acme/shop",
		"acme/shop":            "github.com/acme/shop",
		"acme/shop.git":        "github.com/acme/shop",
		"github.com/acme/shop": "github.com/acme/shop",
		"ACME/Shop":            "github.com/acme/shop",
		"other/api":            "gitlab.com/other/api",
		"shop-admin":           "gitlab.com/other/shop-admin",
	}
	for q, want := range found {
		r, err := Find(repos, q)
		if err != nil {
			t.Errorf("Find(%q): %v", q, err)
			continue
		}
		if r.Key() != want {
			t.Errorf("Find(%q) = %q, want %q", q, r.Key(), want)
		}
	}

	if _, err := Find(repos, "api"); err == nil || !strings.Contains(err.Error(), "several") {
		t.Errorf("Find(api) error = %v, want ambiguity error", err)
	}
	if _, err := Find(repos, "hop"); err == nil {
		t.Error("Find(hop) should not match a partial segment")
	}
	if _, err := Find(repos, ""); err == nil {
		t.Error("Find(\"\") should fail")
	}
}

func TestParseRedactsCredentials(t *testing.T) {
	_, err := Parse("https://user:s3cret@gitlab.com/group/app.git")
	if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "user") {
		t.Errorf("error = %v, want one without the credentials", err)
	}
}
