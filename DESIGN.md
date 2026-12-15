# Kauri — Design

Kauri keeps an up-to-date local copy of the git repositories you care about, so you can
still pull from them when GitHub or GitLab is down, or when a repository is lost.

It is a single Go binary for macOS: a CLI, a TUI, and a launchd job that syncs on a
schedule using plain `git fetch`.

## Goals

- Keep a current copy of each added repository's branches and tags on the local disk.
- Work with any git host reachable over SSH or HTTPS: GitHub, GitLab.com, self-hosted GitLab.
- Run unattended on a schedule and make failures visible, especially failures that go
  unnoticed for weeks (expired keys, revoked access).
- Be simple to install and understand, so it can later be shared and open sourced.

## Non-goals (v1)

- Host APIs: no org/group discovery, tokens, issues, merge requests, wikis, releases or CI data.
- Git LFS objects and submodules.
- Keeping branches and tags the origin has deleted. The copy mirrors the origin as it
  is now. Two guard rails stop the most damaging cases from reaching the copy: an
  origin that suddenly has no branches or tags at all is not mirrored, and the
  history a force-push overwrote stays in the mirror's reflog (see
  [What a mirror protects](#what-a-mirror-protects)).
- Working-tree checkouts. Mirrors are bare repositories that you clone or fetch from.
- Linux and Windows. The scheduler is isolated so they can be added later.
- Notifications. `kauri status` and the TUI are the failure signal for now.

## Concepts

**Mirror.** A bare repository at `<root>/<host>/<path>.git`, for example
`~/kauri/github.com/acme/shop.git` or `~/kauri/gitlab.client.com/team/sub/app.git`.
Only `refs/heads/*` and `refs/tags/*` are fetched. Host-specific refs such as GitHub's
`refs/pull/*` and GitLab's `refs/merge-requests/*` are left out.

**Repo key.** `<host>/<path>`, derived from the URL, e.g. `github.com/acme/shop`. It is
the identity of a repository everywhere in Kauri. Commands accept any unique suffix of
the key, so `shop` or `acme/shop` both work. An ambiguous suffix is an error that lists
the matches.

Supported URL forms:

- `git@host:owner/repo.git` (scp-like SSH)
- `ssh://[user@]host[:port]/owner/repo.git`, also `git+ssh://`
- `https://host/owner/repo.git`, also `http://` and `git://`
- `file:///path/to/repo.git`, with the host `local` in the key

The `.git` suffix is optional. GitLab subgroups (`group/sub/repo`) are supported. A
non-default SSH port is not part of the key.

Refused, because a URL ends up on git's command line, in the config file and in the
log:

- Anything starting with `-`, which git could read as an option (as in
  CVE-2017-1000117), and hosts starting with `-` or `.`.
- Transport helpers, `<transport>::<address>`, such as `ext::`, which run commands.
  Independently of this check, git only ever runs with
  `GIT_ALLOW_PROTOCOL=ssh:https:http:git:file`.
- Credentials in `https://` URLs and passwords in `ssh://` URLs. Git's credential
  helper (the macOS keychain) or an SSH key supplies them instead.
- Paths with `..`, `~`, glob characters, control characters, or a directory ending in
  `.git` before the last part, which would put one mirror inside another.

## Commands

Running `kauri` with no arguments opens the TUI when attached to a terminal, and prints
help otherwise.

| Command | Behaviour |
|---|---|
| `kauri add <url>` | Clones the mirror in the foreground, then adds it to the config. See [Adding a repository](#adding-a-repository). |
| `kauri remove <repo> [--delete] [--yes]` | Removes the repo from the config and state. Files stay on disk unless `--delete` is given, which asks for confirmation unless `--yes`. |
| `kauri list` | Lists keys and mirror paths. |
| `kauri sync [repo...]` | Syncs all repos, or the named ones. Exits 1 if any repo failed. |
| `kauri status [--json]` | Shows per-repo status. Exits 0 when everything is healthy, 1 if anything is failing or stale. |
| `kauri path <repo>` | Prints the mirror's absolute path. |
| `kauri config get [key]` / `kauri config set <key> <value>` | Reads or changes settings. |
| `kauri agent install` / `uninstall` / `status` | Manages the launchd job. |
| `kauri version` | Prints the version, as does `kauri --version`. |

Exit codes: 0 for success, 1 when something failed or needs attention, 2 for a
mistake in how kauri was called (an unknown command or flag, a missing argument), and
128 plus the signal number when interrupted (130 for Ctrl-C).

launchd runs `kauri sync --scheduled`. The `--scheduled` flag changes only locking and
exit behaviour (see [Locking](#locking)).

## Configuration

`~/.config/kauri/config.toml` (or `$XDG_CONFIG_HOME/kauri/config.toml`). Setting
`KAURI_CONFIG_DIR` overrides the directory, which is useful for testing:

```toml
root        = "~/kauri"   # where mirrors live
interval    = "1h"        # how often the scheduled sync runs; minimum 5m
concurrency = 4           # repos synced at the same time
timeout     = "10m"       # per git command; for fetches, the longest stall
stale_after = "24h"       # no successful sync for this long => stale

[[repo]]
url = "git@github.com:acme/shop.git"

[[repo]]
url = "git@gitlab.client.com:team/sub/app.git"
```

- Only `url` is stored per repo. The key and path are derived from it.
- The file is written atomically (temp file + rename). Hand edits are supported, but
  saving from Kauri rewrites the file, so comments are not kept.
- If the file is a symlink, for example into a dotfiles repository, Kauri writes the
  file it points to and keeps the link. An existing file keeps its permissions.
- Kauri creates its config, state and log files readable only by you (0600, in 0700
  directories), and the mirror folder 0700, since mirrors hold private source code.
- The launchd job reads `interval` from the config each time it runs, so changing it
  needs no reinstall.
- `kauri config set root` does not move existing mirrors. It prints the old location;
  you can move the folder yourself, and any mirror missing from the new root is cloned
  again on the next sync.

## State

`~/.config/kauri/state.json`, written atomically after each repo finishes:

```json
{
  "version": 1,
  "last_run": { "started": "…", "finished": "…", "scheduled": true },
  "last_scheduled": "2026-12-15T10:00:00Z",
  "repos": {
    "github.com/acme/shop": {
      "status": "ok",
      "last_attempt": "2026-12-15T10:00:03Z",
      "last_success": "2026-12-15T10:00:03Z",
      "last_error": "",
      "consecutive_failures": 0,
      "default_branch": "main",
      "head_commit": "3f2a1c9…",
      "head_commit_time": "2026-12-14T16:22:10Z"
    }
  },
  "in_progress": ["github.com/acme/api"]
}
```

`last_run.offline` is added when every repository in that run was unreachable.
`kauri status --json` prints a different document, the status report, whose
`version` field changes only when a field is removed or changes meaning.

### Repo status

| Status | Meaning |
|---|---|
| `new` | In the config, never synced successfully. |
| `ok` | The last sync succeeded. |
| `unreachable` | The last sync failed on the network: DNS failure, timeout, connection refused, host down. Expected when offline or when the host has an outage. |
| `failing` | The last sync failed for any other reason: authentication, repository not found, disk error. Needs attention. |
| `syncing` | A sync of this repo is running now (derived, see below). |
| `stale` | Overlay on the above: no successful sync within `stale_after`. |

`unreachable` and `failing` are told apart by matching git's stderr against known
network-error messages. Anything unrecognised counts as `failing`.

## Syncing

### One repository

All git commands run with:

- `GIT_TERMINAL_PROMPT=0`, `GCM_INTERACTIVE=never` and empty askpass programs, so
  nothing can wait for input.
- `GIT_ALLOW_PROTOCOL=ssh:https:http:git:file`, so no URL or config can make git use
  another transport.
- `LC_ALL=C`, so error messages can be classified.
- `GIT_DIR` and similar variables removed, so nothing points git elsewhere.

Commands that contact the origin also get `GIT_SSH_COMMAND`: the SSH command the user's
git would use for that mirror, plus `-o BatchMode=yes -o ConnectTimeout=30
-o ServerAliveInterval=15` and a `ServerAliveCountMax` that adds up to `timeout`. The
command is looked up in the mirror's directory (`git config core.sshCommand`), so a
per-repository setting or a conditional include such as
`[includeIf "hasconfig:remote.*.url:git@github.com:work/**"]` still applies. A
`GIT_SSH_COMMAND` in the environment wins, as it does for git. A `GIT_SSH` program is
left alone, as it takes no options.

Time limits:

- Most commands may run for `timeout` in total.
- A fetch may run as long as it keeps making progress, so a first clone of a large
  repository can finish. It is stopped when no data arrives for `timeout`: over HTTPS
  by `http.lowSpeedLimit=1` and `http.lowSpeedTime`, over SSH by the keepalives above.
  As a last resort it is stopped after 6 hours.
- A command is stopped by sending SIGTERM to its process group, which lets git remove
  its lock files, and SIGKILL 5 seconds later to whatever is left.

Steps:

1. If the mirror is missing, clone it (as in [Adding a repository](#adding-a-repository),
   but non-interactive). If the path exists but is not a bare git repository, fail
   without touching it.
2. Make sure `remote.origin.url` matches the config, so a URL edited in the config is
   used, and set `core.logAllRefUpdates=always`, `gc.reflogExpire=never` and
   `gc.reflogExpireUnreachable=never`.
3. `git ls-remote --symref origin HEAD 'refs/heads/*' 'refs/tags/*'` to learn the
   default branch and whether the origin has any branches or tags. If it has none but
   the mirror has some, stop: the repo becomes `failing` and the mirror is untouched,
   unless the sync was run with `--allow-empty`.
4. `git fetch --prune origin` with the refspecs
   `+refs/heads/*:refs/heads/*` and `+refs/tags/*:refs/tags/*`.
5. Point the mirror's `HEAD` at the default branch. This keeps `git clone <mirror>`
   checking out the right branch, including after a `master` → `main` rename.
6. Read `HEAD`'s commit and commit time for the state file.

Git's own `gc --auto` keeps the mirror tidy; Kauri does no extra maintenance.

If the origin was empty when the mirror was created, its hash format was a guess. When
a later sync fails with "mismatched algorithms" and the mirror still has no refs, Kauri
deletes and re-creates it. A mirror that holds any refs is never re-created.

### A run

- Repos are synced by a worker pool of `concurrency` workers.
- If a repo on a host comes back `unreachable`, the remaining repos on that host are
  marked `unreachable` without trying, so a down host costs at most `concurrency`
  timeouts (those already started), not one per repo.
- Every result is logged and written to the state file as it completes.
- Before a run, Kauri checks that the mirror folder exists. If it is missing while
  repositories had been synced into it, as when it is on a disk that isn't connected,
  the run stops rather than cloning everything again somewhere else.
  `kauri status` reports the problem. A scheduled run logs it and tries again an
  interval later.

### What a mirror protects

A mirror follows its origin, so it is a copy for when the origin is unavailable or
lost, not an archive of everything the origin ever held.

| Happens at the origin | The mirror |
|---|---|
| The host is down, the repository or account is deleted, access is revoked | Keeps its last copy; the repo shows `unreachable` or `failing` |
| Every branch and tag is deleted, or the repository is recreated empty | Keeps its copy; the repo shows `failing` until `kauri sync --allow-empty` |
| A branch is force-pushed | Follows it; the overwritten commits stay in the reflog: `git -C <mirror> reflog <branch>` |
| A branch or tag is deleted | Deletes it too, with its reflog; commits only it held go at the next `gc` |

### Locking

A single lock file, `~/.config/kauri/kauri.lock` (`flock`), is held for the whole of a
sync run, whether started by launchd, the CLI or the TUI.

- A scheduled run that finds the lock held exits 0 quietly.
- A manual `kauri sync` that finds the lock held says a sync is already running and exits 1.
- Checking whether a sync is running (the TUI does it every second) takes a shared lock
  for an instant, so checks never block each other; taking the lock retries for about
  a tenth of a second, so it is never refused just because a check was under way.
- The process holding the lock records which repos are in progress in the state file.
  Readers only treat a repo as `syncing` if the lock is actually held, so a crashed run
  can't leave a repo stuck as `syncing`.

## Adding a repository

`kauri add <url>`:

1. Parse the URL and derive the key and path. Refuse duplicates.
2. Clone in the foreground with stdin and the terminal attached and **without**
   `BatchMode`, so SSH can ask you to accept an unknown host key. That is when you
   confirm the client's GitLab host key, rather than having a background sync fail.
3. The clone is made in `<root>/.kauri-tmp/` and moved into place only on success, so a
   half-finished clone never looks like a mirror and a failed one leaves nothing in the
   mirror folder. A lock per repository there keeps two clones of the same repository
   from clashing, and the leftovers of an interrupted clone are removed by the next.
   A clone is:
   1. `git ls-remote` from a scratch repository whose `origin` is the URL, to learn the
      origin's hash format (SHA-1 or SHA-256, from the length of its object IDs). The
      URL is never an argument to git, and per-repository SSH settings apply.
   2. `git init --bare --object-format=<format>`.
   3. The sync steps above.
4. If the target path already holds a bare repository whose `origin` matches, it is
   adopted instead of cloned.
5. Only after a successful clone is the repo written to the config.

## Scheduling (launchd)

`kauri agent install` writes `~/Library/LaunchAgents/com.majikforestworks.kauri.plist`
and loads it with `launchctl bootstrap gui/<uid>`.

- `ProgramArguments`: `<kauri path> sync --scheduled`. The path is the running binary's
  path; when it is inside Homebrew's Cellar, the stable `/opt/homebrew/bin/kauri`
  symlink is used instead so upgrades don't break the job.
- `StartInterval`: 300, a check every 5 minutes, whatever the `interval` setting.
  Each `sync --scheduled` run syncs only when it is due: no scheduled sync has run
  yet, or the last one started at least `interval` ago (less half a check period of
  tolerance, so an hourly sync stays hourly rather than drifting to 65 minutes). A
  last scheduled sync in the future, after the clock was set back, counts as due.
  Runs that find nothing due exit straight away without logging. Manual syncs don't
  count towards the schedule.

  The checks exist because launchd skips `StartInterval` firings that fall while the
  Mac is asleep instead of catching up (see `man launchd.plist`). With a 5-minute
  check, a sync that was due during sleep runs within 5 minutes of waking, and any
  interval works. `StartCalendarInterval` would catch up on its own but only allows
  clock-aligned intervals.
  A scheduled run that found every repository unreachable, typically because it started
  before the network was up after waking, is tried again after 15 minutes rather than
  a full interval.
- `RunAtLoad`: true, so a check also runs at login and right after install. The first
  install always syncs, as nothing has been synced on schedule yet.
- `EnvironmentVariables`:
  - `PATH`: launchd's default PATH is minimal, so install records the directories of
    the `git` and `ssh` found in your shell's PATH (e.g. Homebrew git).
  - `KAURI_CONFIG_DIR` and `KAURI_LOG_DIR`: the directories the installing command
    used, so the job always reads the same config and writes the same log.
- `ProcessType: Background` and `LowPriorityIO: true`.
- stdout and stderr go to `~/Library/Logs/kauri/launchd.log`, which should normally stay
  empty; it catches crashes.

Install unloads an already-loaded job first. launchd finishes a bootout asynchronously,
so the following bootstrap is retried for a few seconds. Install refuses to run from a
temporary `go run` build, whose binary would soon disappear.

`uninstall` runs `launchctl bootout` and removes the plist. `status` reports whether the
plist exists, whether launchd has it loaded, its runs and last exit code, and problems
that need a reinstall: a job installed by an older Kauri (with a different check
period), a program that no longer exists or differs from the running kauri, or a
different config directory.
It exits 1 when the job is not loaded or has problems.

It is a per-user LaunchAgent, not a system LaunchDaemon, so it runs as you with your SSH
keys and config.

## Logging

`~/Library/Logs/kauri/kauri.log` (or `$KAURI_LOG_DIR/kauri.log`), one line per event
(Go `slog` text format): run start and end, each repo's result and duration, git's
stderr on failure, repos added and removed, job changes and command errors. Only
commands that change something log, so `kauri status` never creates the file. The log is
rotated when a command starts and finds it over 5 MB, keeping one previous file
(`kauri.log.1`). That check also deletes the previous file once its last entry is more
than 90 days old. A long-running process, such as the TUI, notices when another
process has rotated the log and continues in the new file. URLs never contain
credentials (they are refused), and command arguments are redacted before logging in
case they do.

## TUI

Built with Bubble Tea v2, Bubbles and Lip Gloss. The TUI and the CLI are both thin
layers over `internal/core`, and the TUI contains no sync logic of its own. Colours are
the terminal's basic ANSI colours, so they follow its light or dark theme.

**Main screen**

- Header: a kauri tree (green crown, brown trunk) top left, with the name, version and
  a tagline beside it. The tree is left out when the terminal is under 90 columns or
  24 rows, to leave room for the list.
- Info block, in a rounded border under the title:
  - Mirrors: the root folder (shortened from the left when it doesn't fit).
  - Disk: space used by all configured mirrors (allocated blocks, as `du` counts) and
    free space on that volume. It is measured when the TUI starts, after syncs, adds
    and removes, and once a minute, not on every refresh.
  - Repos: the count, broken down by status.
  - Schedule: "every 1h · next in 23m", "off", or "needs attention" when
    `kauri agent status` reports problems. The next run is estimated as the last
    scheduled run plus the interval.
  - Last sync: when, and whether it was scheduled or manual, or "syncing now…".
  - Settings: concurrency, timeout and stale_after.
  The block has two columns when there is room (the right column gets the width it
  needs and the path shrinks), otherwise one.
- One row per repo: key, status (coloured), last successful sync ("12m ago"),
  default branch and age of its latest commit. Widths are counted in terminal cells,
  so wide characters line up. Keys too long for the column are
  shortened from the left (`…/team/app`), keeping the part that tells them apart. When
  the list doesn't fit, it scrolls with the cursor and says how many rows are hidden.
- Footer: messages, then the key bar between two horizontal rules. Prompts and text
  inputs (add, remove, settings) take the key bar's place between the rules. Every
  screen uses the same framed footer.
- The details screen also shows the mirror's size on disk.

**Actions**

| Key | Action |
|---|---|
| `↑`/`↓` or `j`/`k` | Select a repo |
| `s` / `S` | Sync the selected repo / all repos |
| `a` | Add a repo |
| `d` | Remove the selected repo: `k` keeps the mirror on disk, `D` deletes it |
| `enter` | Details: URL, path, sync times, last error in full with a hint, and ready-to-copy `git remote add` and `git clone` lines |
| `l` | View the end of the log |
| `c` | Settings: root, interval, concurrency, timeout, stale_after, validated as you save |
| `i` | Turn the schedule on (install the launchd job) or off (uninstall, after confirming) |
| `r` | Refresh now |
| `q` | Quit |

**Behaviour**

- The TUI re-reads the state file about once a second, so a scheduled sync running in
  the background shows up live.
- Syncs started from the TUI run in-process and take the same lock. If a sync is
  already running, the TUI says so instead of starting another.
- Adding a repo suspends the TUI (`tea.ExecProcess`) and runs `kauri add --wait <url>`
  in the terminal, so host-key prompts and clone progress work exactly as on the
  command line. The hidden `--wait` flag keeps the result on screen until Enter.
- Quitting during a sync started from the TUI cancels it, so git stops cleanly, and
  quits once it has wound down.

## Using a mirror

When the origin is unavailable:

```sh
# In an existing working copy
git remote add kauri "$(kauri path shop)"
git fetch kauri

# Or a fresh working copy
git clone "$(kauri path shop)" shop
```

Mirrors are only ever written by Kauri. Don't push to them: the next sync overwrites
anything that differs from the origin.

## Project layout

```
cmd/kauri/          main package
internal/repo/      URL parsing, keys, mirror paths, suffix lookup
internal/config/    config file: load, validate, atomic save
internal/state/     state file: load, atomic save, derived status
internal/gitx/      running git: environment, timeouts, error classification
internal/syncer/    clone, sync one repo, worker pool, per-host short-circuit
internal/lock/      flock wrapper
internal/fileutil/  atomic writes and locked read-modify-write
internal/agent/     launchd plist generation and launchctl
internal/logging/   kauri.log with rotation
internal/humanize/  "12m ago" and similar
internal/core/      the operations: sync, add, remove, settings, status, agent
internal/cli/       Cobra commands over core
internal/tui/       Bubble Tea app over core
bin/ci              the CI checks, run locally and by GitHub Actions
packaging/homebrew/ the Homebrew formula, for the tap
```

Releases are built by GoReleaser from a tag; see [RELEASING.md](RELEASING.md).

Dependencies: Cobra, Bubble Tea / Bubbles / Lip Gloss, a TOML library. Everything else
comes from the standard library.

## Testing

- `repo`: table tests for URL parsing, keys and suffix matching.
- `gitx` and `syncer`: tests against real local bare repositories used as origins via
  `file://` URLs, with no network. Covers first clone, new commits, force-push, deleted
  branch, deleted tag, default-branch rename, origin removed, a path that is not a git
  repo, and timeouts.
- Error classification: tests against captured git/SSH stderr samples.
- `agent`: golden-file test of the generated plist; `launchctl` sits behind an
  interface so it is not called in tests.
- `tui`: tests drive the model with key presses against local origins and a fake
  launchd, and check the rendered view: syncing, a sync running elsewhere, failures
  with hints, removing with and without deleting, adding, settings validation,
  turning the schedule on and off, the log, quitting during a sync, narrow terminals.
- Security regressions: URLs that git could read as options or that use transport
  helpers are refused and never run anything; `ext::` is refused even when the git
  config allows it; credentials are neither accepted nor logged.
- Tests that use git hide the developer's own git config (`GIT_CONFIG_GLOBAL`), so
  settings such as `url.insteadOf` can't change their outcome.
- CI: `bin/ci`, run by GitHub Actions on macOS with the latest patch releases of the
  oldest and newest supported Go: gofmt, `go mod tidy -diff`, `go vet`, staticcheck,
  govulncheck, `go test -race` and a build.

## Requirements

- macOS.
- git 2.29 or later, for SHA-256 repositories and `--object-format`.
- Go 1.26 or later to build.

## Possible later work

- Linux support with a systemd user timer.
- macOS notifications when a repo has been failing or stale for a while.
- Optional LFS and submodule support.

A Homebrew formula deliberately has no `service` block: `kauri agent install` manages
the launchd job, and `brew services` would add a second one.
