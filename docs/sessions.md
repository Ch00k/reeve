# Where Reeve finds sessions

What Reeve reads to list the sessions of Claude Code and Codex, how it finds their tmux panes, and how its terminal UI
stops them. The web page reads the same sources.

## Claude Code

Reeve runs `claude agents --json` for each config, so `claude` must be on `PATH` to list Claude Code sessions. Without
it, Reeve lists only Codex sessions.

It checks `~/.claude`, `CLAUDE_CONFIG_DIR` and every `~/.claude-*` directory with a `sessions` or `jobs` directory. The
source column shows the profile, for example `claude` or `claude-work`. For other locations, set
`REEVE_CLAUDE_CONFIG_DIRS` to a colon-separated list of paths.

```
REEVE_CLAUDE_CONFIG_DIRS="$HOME/config/team:$HOME/config/personal" reeve
```

Reeve reads transcripts and runs commands in the selected session's config. Before stopping or removing a session, check
the profile path above the confirmation. Reeve queries profiles in parallel. If a query fails or takes over 3 seconds,
its sessions stay visible with state `unknown`. You can still read their last messages and go to their last known panes.
You can stop them again when the profile refreshes successfully. Codex sessions stay visible in the same way.

- The title and last messages are read from the end of the session's transcript, `projects/*/<session id>.jsonl`. The
  title is the latest one Claude Code generated for the conversation (its `ai-title` records). A session has no title
  until Claude Code writes the first one. Tool calls and results, subagent messages and harness-injected messages
  (slash-command output, interrupt notices, task notifications, reminders) are not counted as messages. A session whose
  transcript has been deleted shows no title or messages.
- The age is the time since the session started, as `claude agents` reports it.
- A session that waits for you shows why, for example `waiting: permission prompt`.
- An interactive session's tmux pane is the one whose terminal its process has. If you suspend a session and start
  another agent in the same pane, the pane belongs to that agent. When the app itself runs in tmux, going to a pane runs
  `tmux switch-client -t <pane>`. Background sessions have no pane. Inside tmux, press `t` for the `claude attach`
  command for the session's profile. If it wraps, widen the pane before copying it.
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

## Codex

Reeve lists local Codex threads with a held writer lock in `~/.codex/thread-writer-locks` and a matching transcript
under `~/.codex/sessions`. Set `CODEX_HOME` to use a different Codex directory. Saved conversations and subagents are
omitted. A new conversation has no transcript yet and is listed only if its tmux pane is known. On Linux, Reeve reads
`/proc/locks` to identify active writers. On Btrfs it also checks the writer's open file in `/proc` to distinguish
snapshots.

The kind identifies the client, such as `cli` or `exec`. The name is the last eight characters of the thread ID. The
title comes from `session_index.jsonl`. Age is measured from the start of the conversation, including time before a
resume. The directory reflects the latest thread settings or turn. The messages window reads completed user and
assistant items. After you go back to an earlier message, it leaves out what came after that message. The terminal UI
can't stop Codex sessions.

The latest turn determines whether a session is `busy` or `idle`. Codex doesn't record approvals, so Reeve reads them,
and open questions, from the screen of the session's pane: `waiting: permission prompt` or `waiting: input needed`.
Without a known pane, a waiting session shows as `busy`.

Reeve finds the pane of a conversation by the ID in the [terminal title](setup.md#terminal-title-of-codex). This also
works for sessions of the Codex daemon. While you have a side chat open, the pane belongs to the side chat. While you
look at a subagent, or if another Codex is suspended in the same pane, the pane belongs to no conversation.
