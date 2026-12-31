# reeve

A terminal UI for running Claude Code and Codex sessions on this machine. It refreshes every 3 seconds.

The table shows each session's kind, state, source, name, working directory, title and age. Sort by any column, youngest
first by default. In narrow terminals, the table keeps the source and name visible. Open a session's last messages to
read replies rendered as Markdown. For Claude Code, you can also switch to a tmux pane or stop a session.

## Installation

On Linux or macOS, amd64 or arm64, download the latest release binary into the first writable directory on `PATH` out of
`~/.local/bin`, `~/bin` and `/usr/local/bin`:

```
curl -fsSL https://raw.githubusercontent.com/Ch00k/reeve/main/install.sh | sh
```

The script checks the binary against the release's `SHA256SUMS`. Running it again upgrades. Alternatively, with Go
installed:

```
go install github.com/Ch00k/reeve@latest
```

## Usage

```
reeve [-messages N]
```

`-messages` sets how many of a session's last messages the messages window shows (3 by default). `-version` prints the
version.

| Key                       | Action                                                     |
| ------------------------- | ---------------------------------------------------------- |
| up/down, j/k, pgup/pgdown | select a session                                           |
| o                         | sort by the next column                                    |
| O                         | reverse the sort order                                     |
| m                         | open the selected session's messages window                |
| t                         | go to the Claude Code session's pane (inside tmux)          |
| s                         | ask to stop the Claude Code session                        |
| y/enter                   | confirm                                                    |
| n/esc                     | cancel                                                     |
| r                         | refresh now                                                |
| q, ctrl+c                 | quit                                                       |

In the messages window, which opens scrolled to the end:

| Key                         | Action                 |
| --------------------------- | ---------------------- |
| up/down, j/k                | scroll a line          |
| pgup/pgdown, b/f, space     | scroll a page          |
| u/d                         | scroll half a page     |
| home/end, g/G               | go to the top / bottom |
| m, esc                      | close the window       |

## Session sources

### Claude Code

Reeve runs `claude agents --json` for each config, so `claude` must be on `PATH` to list Claude Code sessions.
It checks `~/.claude`, `CLAUDE_CONFIG_DIR` and every `~/.claude-*` directory with a `sessions` or `jobs` directory.
The source column shows the profile, for example `claude` or `claude-work`. For other locations, set
`REEVE_CLAUDE_CONFIG_DIRS` to a colon-separated list of paths.

```
REEVE_CLAUDE_CONFIG_DIRS="$HOME/config/team:$HOME/config/personal" reeve
```

Reeve reads transcripts and tmux pane IDs and runs commands in the selected session's config.
Before stopping or removing a session, check the profile path above the confirmation.
Reeve queries profiles in parallel. If a query fails or takes over 3 seconds, its sessions stay visible with
state `unknown`. You can still read their last messages. Session controls return when the profile refreshes
successfully.

- The title and last messages are read from the end of the session's transcript,
  `projects/*/<session id>.jsonl`. The title is the latest one Claude Code generated for the conversation
  (its `ai-title` records), the same one the Mac notifications show. A session has no title until Claude Code writes
  the first one. Tool calls and results, subagent messages and
  harness-injected messages (slash-command output, task notifications, reminders) are not counted as messages. A
  session whose transcript has been deleted shows no title or messages.
- The age is the time since the session started, as `claude agents` reports it.
- An interactive session's tmux pane is the one Claude Code recorded in `sessions/<pid>.json` when it started,
  shown with its current location when the tmux server still has that pane. When the app itself runs in tmux, going to
  it runs `tmux switch-client -t <pane>`. Background sessions have no pane. Inside tmux, press `t` for the
  `claude attach` command for the session's profile. If it wraps, widen the pane before copying it.
- Stopping a background session runs `claude stop <id>`; its conversation stays resumable.
- `claude stop` and `claude rm` confirm through Claude Code's background service but do not start it, and the service
  runs only while something needs it. So when a background session's process has died while its record still lists it as
  running, the service is down and both commands fail with "the background service may be restarting". When the service
  is down, the app starts it (`claude daemon run`) for the command and shuts it down afterwards with
  `claude daemon stop --any --keep-workers`, which leaves any background session started meanwhile running.
- When `claude stop` still fails on a background session, the app shows the error and offers to remove the session
  instead with `claude rm <id>`. That deletes the session and its worktree, so it can't be resumed; Claude Code refuses
  when the worktree holds unpushed or uncommitted work, and the refusal is shown.
- Stopping an interactive session sends SIGTERM to its process, on which Claude Code cleans up and exits. The session
  list is fetched again first, and the signal is sent only if that pid still belongs to the same session.

### Codex

Reeve lists local Codex threads with a held writer lock in `~/.codex/thread-writer-locks` and a matching transcript
under `~/.codex/sessions`. Set `CODEX_HOME` to use a different Codex directory. Saved conversations, subagents and
threads without a transcript are omitted. On Linux, Reeve reads `/proc/locks` to identify active writers.
On Btrfs it also checks the writer's open file in `/proc` to distinguish snapshots.

The kind identifies the client, such as `cli` or `exec`. The name is the last eight characters of the thread ID.
The title comes from `session_index.jsonl`. Age is measured from the start of the conversation, including time before
a resume. The directory reflects the latest thread settings or turn. The latest turn determines the state.
The messages window reads completed user and assistant items. Codex sessions are read-only.

## Development

```
make build    # bin/reeve, a static binary
make test
make lint     # golangci-lint, fixing what it can
make install  # copies bin/reeve to ~/.local/bin
```

Cross-compile for a Mac with `GOOS=darwin GOARCH=arm64 make build`. `pre-commit install` sets up the hooks in
`.pre-commit-config.yaml`.

CI (`.github/workflows/ci.yml`) lints and runs the tests on Linux and macOS for every push to `main` and every pull
request. The tests of tmux and processes run against tmux servers of their own, with bash, zsh and fish. They skip a
program that is not installed, but fail in CI. The tests that run the real `claude` CLI use temporary configs and skip
where it is not installed, CI included.

## Releasing

```
make release-patch  # or release-minor, release-major
```

This tags the next `vX.Y.Z` on `main` and pushes it. CI then builds the binaries for Linux and macOS on amd64 and arm64
(`make dist`) and publishes them, with their `SHA256SUMS`, as a GitHub release. The binary's version is the tag, which
Go stamps into it at build time; a build of an untagged commit reports a pseudo-version.
