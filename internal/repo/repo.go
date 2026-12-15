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
//	ssh://[user@]host[:port]/owner/repo.git   (also git+ssh://)
//	https://host/owner/repo.git               (also http:// and git://)
//	file:///path/to/repo.git
//
// It refuses anything git could read as an option or as another transport,
// and credentials in https URLs, which would be stored and logged in plain
// text.
func Parse(raw string) (Repo, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Repo{}, errors.New("empty repository URL")
	}
	if strings.HasPrefix(s, "-") {
		return Repo{}, fmt.Errorf("invalid repository URL %q: must not start with \"-\"", raw)
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return Repo{}, fmt.Errorf("invalid repository URL %q: contains control characters", raw)
	}

	var host, path string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return Repo{}, fmt.Errorf("invalid repository URL %q: %w", raw, err)
		}
		switch u.Scheme {
		case "https", "http":
			if u.User != nil {
				return Repo{}, fmt.Errorf("repository URL %q contains credentials: remove them and let git's credential helper "+
					"(the macOS keychain) supply them, as URLs are stored and logged in plain text", Redact(s))
			}
			host = u.Hostname()
			path = u.Path
		case "ssh", "git+ssh", "git":
			if _, hasPassword := u.User.Password(); hasPassword {
				return Repo{}, fmt.Errorf("repository URL %q contains a password: use an SSH key instead", Redact(s))
			}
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
		if strings.HasPrefix(s[colon:], "::") {
			return Repo{}, fmt.Errorf("unsupported repository URL %q: git transport helpers (<transport>::<address>) are not allowed", raw)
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
	if !validHost(host) {
		return Repo{}, fmt.Errorf("repository URL %q has an invalid host %q", raw, host)
	}

	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.TrimRight(path, "/")
	if path == "" {
		return Repo{}, fmt.Errorf("repository URL %q has no repository path", raw)
	}
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "~") ||
			strings.ContainsAny(seg, `\*?[`) ||
			// A directory ending in .git would put one mirror inside another.
			(i < len(segs)-1 && strings.HasSuffix(seg, ".git")) {
			return Repo{}, fmt.Errorf("repository URL %q has an unsupported path %q", raw, path)
		}
	}

	return Repo{URL: s, Host: host, Path: path}, nil
}

// validHost accepts host names and IP addresses: letters, digits, dots,
// hyphens, underscores and the colons of an IPv6 address, not starting with a
// dot or hyphen.
func validHost(h string) bool {
	if h == "." || h == ".." || strings.HasPrefix(h, ".") || strings.HasPrefix(h, "-") {
		return false
	}
	for _, c := range h {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '-', c == '_', c == ':':
		default:
			return false
		}
	}
	return true
}

// Redact hides the user information in a URL, for messages and logs. Other
// text is returned unchanged.
func Redact(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil || u.User == nil {
		return s
	}
	u.User = url.User("REDACTED")
	return u.String()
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
