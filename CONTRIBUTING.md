# Contributing to Kauri

Thanks for taking the time. Bug reports, fixes and small improvements are welcome.

## Before you start

- Kauri is deliberately small: it mirrors git branches and tags on macOS, with the
  user's own git. Read the goals and non-goals in [DESIGN.md](DESIGN.md) before
  proposing a feature, and for anything bigger than a fix, open an issue first so we
  can agree on the approach.
- Security problems: please don't open an issue. See [SECURITY.md](SECURITY.md).

## Development

You need macOS, Go 1.27 or later and git 2.29 or later.

```sh
go build -o kauri ./cmd/kauri
bin/ci
```

`bin/ci` runs everything CI runs: gofmt, `go mod tidy -diff`, `go vet`, staticcheck,
govulncheck, `go test -race` and a build. Please make sure it passes before opening a
pull request. If govulncheck reports a vulnerability in the Go standard library,
update Go.

To try a build without touching your real setup, point Kauri at scratch folders:

```sh
export KAURI_CONFIG_DIR=/tmp/kauri-dev/config KAURI_LOG_DIR=/tmp/kauri-dev/logs
./kauri config set root /tmp/kauri-dev/mirrors
./kauri add https://github.com/spf13/pflag.git
./kauri
```

Avoid `kauri agent install` with a development build: the launchd job would run that
binary every 5 minutes. If you do, remove it again with `kauri agent uninstall`.

## Guidelines

- Tests: the sync code is tested against real local git repositories via `file://`
  URLs, without network access. Add a test for a fix where you can, especially for
  anything touching URLs, git's environment or deleting files.
- Keep `README.md` and `DESIGN.md` true: if behaviour changes, change them in the same
  pull request.
- Messages: say what happened and what to do about it, in plain words.
- Commits: one logical change each, with a message whose first line says what it does.
- Add a line to the Unreleased section of [CHANGELOG.md](CHANGELOG.md) for anything a
  user would notice.

By contributing, you agree that your contributions are licensed under the project's
[MIT licence](LICENSE).
