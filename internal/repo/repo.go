// Package repo turns git remote URLs into Kauri's repository identity: a key of
// the form <host>/<path> and the location of the mirror on disk.
package repo

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
)

// LocalHost is the host part of the key for file:// URLs.
const LocalHost = "local"

// Repo is a repository identified by its remote URL.
type Repo struct {
	URL  string // the URL as given by the user
	Host string // lower-case host name, without user or port
	Path string // slash-separated path without a leading slash or ".git" suffix
}

// Key is the repository's identity in Kauri, e.g. "github.com/acme/shop".
func (r Repo) Key() string { return r.Host + "/" + r.Path }

// MirrorPath is where the bare mirror lives under root.
func (r Repo) MirrorPath(root string) string {
	return filepath.Join(root, r.Host, filepath.FromSlash(r.Path)+".git")
}

// Parse parses a git remote URL in one of the forms Kauri supports:
//
//	git@host:owner/repo.git
//	ssh://[user@]host[:port]/owner/repo.git
//	https://host/owner/repo.git
//	file:///path/to/repo.git
func Parse(raw string) (Repo, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Repo{}, errors.New("empty repository URL")
	}

	var host, path string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return Repo{}, fmt.Errorf("invalid repository URL %q: %w", raw, err)
		}
		switch u.Scheme {
		case "ssh", "git+ssh", "https", "http", "git":
			host = u.Hostname()
			path = u.Path
		case "file":
			if u.Host != "" && u.Host != "localhost" {
				return Repo{}, fmt.Errorf("invalid repository URL %q: file URLs must not name a host", raw)
			}
			host = LocalHost
			path = u.Path
		default:
			return Repo{}, fmt.Errorf("unsupported URL scheme %q in %q", u.Scheme, raw)
		}
	} else {
		// scp-like syntax: [user@]host:path. Git only treats it as such when the
		// colon comes before any slash.
		colon := strings.Index(s, ":")
		slash := strings.Index(s, "/")
		if colon <= 0 || (slash >= 0 && slash < colon) {
			return Repo{}, fmt.Errorf("unrecognised repository URL %q (expected e.g. git@github.com:owner/repo.git)", raw)
		}
		host = s[:colon]
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		path = s[colon+1:]
	}

	host = strings.ToLower(host)
	if host == "" {
		return Repo{}, fmt.Errorf("repository URL %q has no host", raw)
	}
	if strings.ContainsAny(host, `/\`) {
		return Repo{}, fmt.Errorf("repository URL %q has an invalid host", raw)
	}

	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.TrimRight(path, "/")
	if path == "" {
		return Repo{}, fmt.Errorf("repository URL %q has no repository path", raw)
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "~") || strings.Contains(seg, `\`) {
			return Repo{}, fmt.Errorf("repository URL %q has an unsupported path %q", raw, path)
		}
	}

	return Repo{URL: s, Host: host, Path: path}, nil
}

// NormalizeQuery turns user input naming a repo into the form compared with keys.
func NormalizeQuery(q string) string {
	q = strings.TrimSpace(q)
	q = strings.Trim(q, "/")
	q = strings.TrimSuffix(q, ".git")
	return strings.ToLower(q)
}

// Find returns the repo whose key equals query or ends with "/"+query.
// An exact key match wins over suffix matches.
func Find(repos []Repo, query string) (Repo, error) {
	q := NormalizeQuery(query)
	if q == "" {
		return Repo{}, errors.New("no repository given")
	}
	var matches []Repo
	for _, r := range repos {
		k := strings.ToLower(r.Key())
		if k == q {
			return r, nil
		}
		if strings.HasSuffix(k, "/"+q) {
			matches = append(matches, r)
		}
	}
	switch len(matches) {
	case 0:
		return Repo{}, fmt.Errorf("no repository matches %q", query)
	case 1:
		return matches[0], nil
	default:
		keys := make([]string, len(matches))
		for i, m := range matches {
			keys[i] = m.Key()
		}
		sort.Strings(keys)
		return Repo{}, fmt.Errorf("%q matches several repositories: %s", query, strings.Join(keys, ", "))
	}
}
