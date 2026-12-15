# Kauri

Kauri keeps an up-to-date local copy of the git repositories you care about, so you can
still pull from them when GitHub or GitLab is down, or when a repository is lost.

It is a single binary for macOS. You add repositories once; a launchd job then fetches
them on a schedule with plain `git fetch`. There is a command-line interface for
scripting and an interactive terminal view for keeping an eye on things.

```
   ▄▟███▙▄ ▄▟████▙▄  Kauri
 ▄████████████████▙  Local mirrors of your git repositories
  ▀▀▀▀▜▙▀▀▜▛▀▀▟▛▀▀▀  ╭──────────────────────────────────────────────────────────────────╮
        ▝▚▖▐▌▗▞▘     │ Mirrors   ~/kauri                   Schedule  every 1h · next in 23m │
          ▐██▌       │ Disk      1.2 GB used · 180 GB free Last sync 37m ago · scheduled   │
          ▐██▌       │ Repos     14 · 13 ok · 1 failing    Settings  4 parallel · 10m …    │
         ▄████▄      ╰──────────────────────────────────────────────────────────────────╯
```

## Features

- **Exact copies.** Each repository is a bare mirror of the origin's branches and tags,
  updated with `git fetch --prune`, so it matches the origin as it is now.
- **Any git host.** GitHub, GitLab.com, self-hosted GitLab, or anything else you can
  reach over SSH or HTTPS. No API tokens and no webhooks.
- **Your git, your keys.** Kauri runs the `git` you already use, with your SSH keys,
  `~/.ssh/config`, credential helpers, and per-repository or conditional
  `core.sshCommand` settings.
- **Unattended.** A per-user launchd job syncs every hour (configurable). It checks
  every 5 minutes whether a sync is due, so a sync missed while the Mac was asleep
  runs soon after it wakes.
- **Problems are visible.** A host being down is told apart from a problem that needs
  you, such as an expired key, and anything that hasn't synced for a day is flagged
  as stale.
- **Guard rails.** A mirror is never deleted because its origin disappeared or was
  emptied, and history overwritten by a force-push stays recoverable. See
  [What a mirror protects](#what-a-mirror-protects).
- **Careful with your machine.** Background syncs never wait for input, URLs that
  could make git run commands are refused, and Kauri's files are readable only by you.
- **SHA-1 and SHA-256 repositories** are both supported.

## Requirements

- macOS.
- git 2.29 or later. The git that comes with Xcode's command line tools is fine.
- Access to your repositories that works without typing anything, because scheduled
  syncs run unattended: SSH keys without a passphrase or loaded in an agent, or HTTPS
  credentials stored in the macOS keychain.
- Go 1.26 or later, to build Kauri.

## Install

With [Homebrew](https://brew.sh):

```sh
brew install majik-forest-works/tap/kauri
```

Or with Go:

```sh
go install github.com/Majik-Forest-Works/kauri/cmd/kauri@latest
```

This puts `kauri` in `$(go env GOPATH)/bin`, usually `~/go/bin`. Make sure that folder
is on your `PATH`. If you switch between a Homebrew and a `go install` copy, run
`kauri agent install` again so the launchd job runs the one you kept.

To build from a checkout instead:

```sh
git clone git@github.com:Majik-Forest-Works/kauri.git
cd kauri
go build -o kauri ./cmd/kauri
```

## Quick start

```sh
# Add repositories. The first clone runs in your terminal, so ssh can ask you to
# accept a new host's key.
kauri add git@github.com:acme/shop.git
kauri add git@gitlab.client.com:team/app.git

# Sync on a schedule: installs a launchd job that syncs every hour.
kauri agent install

# Check on things.
kauri status
kauri          # the interactive view
```

Mirrors live in `~/kauri`, laid out by host and path:

```
~/kauri/github.com/acme/shop.git
~/kauri/gitlab.client.com/team/app.git
```

## When the origin is down

Use the mirror like any other remote:

```sh
# In an existing working copy
git remote add kauri "$(kauri path shop)"
git fetch kauri
git checkout -b hotfix kauri/main

# Or a fresh working copy
git clone "$(kauri path shop)" shop
```

`kauri path` accepts the repository's full key or any unique ending of it, such as
`shop` or `acme/shop`.

Mirrors are only ever written by Kauri. Don't push to them: the next sync overwrites
anything that differs from the origin.

## The interactive view

Run `kauri` without a command in a terminal. It shows every repository's status and
refreshes every second, so a scheduled sync shows up as it runs.

| Key | Action |
|---|---|
| `↑`/`↓` or `j`/`k` | Select a repository |
| `s` / `S` | Sync the selected repository / all repositories |
| `a` | Add a repository |
| `d` | Remove the selected repository, keeping (`k`) or deleting (`D`) its mirror |
| `enter` | Details: sync times, the last error with a hint, size, and how to use the mirror |
| `l` | The log |
| `c` | Settings |
| `i` | Turn the schedule on or off |
| `r` | Refresh now |
| `q` | Quit |

## Commands

| Command | What it does |
|---|---|
| `kauri add <git-url>` | Clones a repository's mirror, then adds it to the list |
| `kauri remove <repo> [--delete]` | Stops syncing a repository. Its mirror stays on disk unless `--delete` is given |
| `kauri list` | Lists repositories and their mirror paths |
| `kauri sync [repo...] [--allow-empty]` | Syncs all repositories, or the named ones, now. `--allow-empty` lets an emptied origin empty its mirror |
| `kauri status [--json]` | Shows how up to date each mirror is |
| `kauri path <repo>` | Prints a mirror's path |
| `kauri config get [setting]` | Shows settings |
| `kauri config set <setting> <value>` | Changes a setting |
| `kauri agent install` | Installs or updates the launchd job. It syncs straight away if a sync is due |
| `kauri agent uninstall` | Removes the launchd job |
| `kauri agent status` | Shows whether the launchd job is installed, loaded and up to date |
| `kauri version` | Prints the version |

`kauri status` and `kauri agent status` exit with status 1 when something needs
attention, so they work in scripts and monitoring. A mistake in the command itself,
such as an unknown flag, exits with 2. `kauri status --json` has a `version` field that
changes only when a field is removed or changes meaning.

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `root` | `~/kauri` | Where mirrors live |
| `interval` | `1h` | How often the scheduled sync runs (minimum `5m`) |
| `concurrency` | `4` | Repositories synced at the same time |
| `timeout` | `10m` | Limit for each git command. A fetch may take longer, as long as data keeps arriving; it is stopped once nothing has arrived for this long |
| `stale_after` | `24h` | A repository without a successful sync for this long is stale |

Change them with `kauri config set`, in the interactive view (`c`), or by editing
`~/.config/kauri/config.toml`. Saving from Kauri rewrites the file, so comments in it
are not kept; a symlinked file, as in a dotfiles setup, stays a symlink. The launchd
job reads the interval from the config each time it checks, so changing it needs no
reinstall.

Changing `root` does not move existing mirrors: move the folder yourself, or the next
sync clones them again in the new place. If the mirror folder goes missing, for
example on a disk that isn't connected, syncs stop and `kauri status` says so, rather
than cloning everything again elsewhere.

## Repository URLs

`git@host:owner/repo.git`, `ssh://`, `https://`, `http://`, `git://` and `file://` URLs
are supported. Refused:

- Credentials in a URL, such as `https://user:token@host/…`: URLs are stored and
  logged in plain text. Let git's credential helper keep them in the macOS keychain,
  or use an SSH key.
- URLs that git could read as an option, transport helpers such as `ext::`, and paths
  that would put a mirror outside the mirror folder or inside another mirror.

## What a mirror protects

A mirror follows its origin. It is a copy for when the origin is unavailable or lost,
not an archive of everything the origin ever held.

| Happens at the origin | The mirror |
|---|---|
| The host is down, or the repository, account or your access is gone | Keeps its last copy. The repository shows as `unreachable` or `failing` |
| Every branch and tag is deleted, or the repository is recreated empty | Keeps its copy and shows `failing`. `kauri sync --allow-empty <repo>` lets it follow |
| A branch is force-pushed | Follows it. The overwritten commits stay in the mirror's reflog: `git -C "$(kauri path shop)" reflog main` |
| A branch or tag is deleted | Deletes it too. Commits only it held are removed at git's next cleanup |

## How it works

- **Mirrors** are bare repositories that fetch `refs/heads/*` and `refs/tags/*` only.
  Host-specific refs such as GitHub's `refs/pull/*` are left out.
- **A sync** asks the origin for its default branch, runs `git fetch --prune`, and
  points the mirror's `HEAD` at the default branch, so a clone of the mirror checks
  out the right branch even after a `master` → `main` rename.
- **Statuses:**

  | Status | Meaning |
  |---|---|
  | `ok` | The last sync succeeded |
  | `unreachable` | The last sync could not reach the host: offline, DNS, timeout, host down. Not your problem, unless it lasts |
  | `failing` | The last sync failed for another reason, such as authentication or a missing repository. Needs attention |
  | `stale` | No successful sync within `stale_after` |

  When one repository's host is unreachable, the others on that host are skipped for
  that run, so an outage doesn't cost a timeout per repository. A scheduled sync that
  finds every host unreachable, as when it runs before the network is up after
  waking, is tried again after 15 minutes instead of a full interval.
- **Background syncs never prompt.** git runs with terminal prompts disabled and ssh
  in batch mode, and every git command has a time limit.
- **Locking.** Only one sync runs at a time, whether started by launchd, the command
  line or the interactive view.

## Files

| Path | Contents |
|---|---|
| `~/.config/kauri/config.toml` | Settings and the repository list |
| `~/.config/kauri/state.json` | The outcome of each repository's last sync |
| `~/Library/Logs/kauri/kauri.log` | Log of syncs and changes. Rotated at 5 MB; the previous file is deleted after 90 days |
| `~/Library/Logs/kauri/launchd.log` | Output of the launchd job. Normally empty |
| `~/Library/LaunchAgents/com.majikforestworks.kauri.plist` | The launchd job |
| `~/kauri/.kauri-tmp/` | Clones in progress, and one small lock file per repository |

`KAURI_CONFIG_DIR` and `KAURI_LOG_DIR` override the config and log folders.

When the launchd job is installed, macOS shows a "Background Items Added"
notification naming `kauri`. The job is listed with the login items in System
Settings → General, where turning it off stops the scheduled syncs.

## Troubleshooting

**`Host key verification failed`.** ssh doesn't know the host yet and can't ask during
a background sync. Run `kauri add` in a terminal, or connect once with
`ssh -T git@<host>`, and accept the key.

**`Permission denied (publickey)`.** Your SSH key doesn't have access, or isn't
available to the background job. Check with `ssh -T git@<host>`. Keys with a
passphrase must be loaded in an agent.

**A repository is `stale`.** Look at its last error in `kauri status` or the
interactive view (`enter`). If every repository is stale, check `kauri agent status`.

**A repository is `failing` with "the origin has no branches or tags".** Someone
emptied or recreated the repository at the origin. The mirror still holds its last
copy. If that was intended, run `kauri sync --allow-empty <repo>`.

**`kauri agent status` lists problems.** It says what is wrong and how to fix it,
usually by running `kauri agent install` again, for example after moving the `kauri`
binary or upgrading from an older Kauri.

## Uninstall

Remove the launchd job first, while `kauri` is still installed:

```sh
kauri agent uninstall
rm -rf "$(kauri config get root)"                # the mirrors
rm -rf ~/.config/kauri ~/Library/Logs/kauri      # settings, state and logs
rm "$(command -v kauri)"
```

## Not covered

Kauri copies git data only. Issues, merge and pull requests, wikis, CI settings,
releases, Git LFS objects and submodules are not mirrored. It runs on macOS only.

## Development

```sh
bin/ci
```

runs the same checks as CI on GitHub: formatting, `go mod tidy`, `go vet`, staticcheck,
govulncheck, the tests with the race detector, and a build. GitHub Actions runs this
script too, so a local pass means CI passes. The design and its reasoning are in
[DESIGN.md](DESIGN.md). See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull
request.

## License

MIT. See [LICENSE](LICENSE).
