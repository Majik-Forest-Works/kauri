# Changelog

All notable changes to Kauri are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Changed

- Building Kauri needs Go 1.27 or later. `go install` with an older Go fetches
  Go 1.27 automatically.

## [0.1.0] - 2026-12-15

The first release.

### Added

- Bare mirrors of branches and tags, kept up to date with `git fetch --prune`,
  for any host reachable over SSH or HTTPS. SHA-1 and SHA-256 repositories.
- Commands: `add`, `remove`, `list`, `sync`, `status` (with `--json`), `path`,
  `config`, `agent install/uninstall/status` and `version`.
- A launchd job that checks every 5 minutes whether a sync is due, so syncs missed
  during sleep run soon after waking.
- An interactive view: run `kauri` in a terminal.
- Guard rails: an origin emptied of all branches and tags is not mirrored without
  `sync --allow-empty`, and history overwritten by force-pushes stays in the
  mirror's reflog.
- Refusal of URLs that git could read as options, transport helpers such as `ext::`,
  and credentials in URLs.

[Unreleased]: https://github.com/Majik-Forest-Works/kauri/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/Majik-Forest-Works/kauri/releases/tag/v0.1.0
