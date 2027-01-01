# reeve

A terminal UI for running Claude Code and Codex sessions on this machine. It refreshes every 3 seconds. There is also a
[web page](#web-page) that lists the sessions by their tmux windows, sends prompts to them, and starts and closes agents.
It also shows how full an agent's context is and how much of your limits is used.

The table shows each session's kind, state, source, name, working directory, title and age. Sort by any column, youngest
first by default. In narrow terminals, the table keeps the source and name visible. Open a session's last messages to
read replies rendered as Markdown, or switch to its tmux pane. You can also stop Claude Code sessions.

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
reeve web -local [-listen ADDRESS] [-claude COMMAND] [-codex COMMAND]
reeve web -url ADDRESS [-listen ADDRESS] [-claude COMMAND] [-codex COMMAND]
reeve enroll NAME
reeve passkeys
reeve revoke NAME
reeve statusline [COMMAND...]
```

`-messages` sets how many of a session's last messages the messages window shows (3 by default). `-version` prints the
version.

| Key                       | Action                                                     |
| ------------------------- | ---------------------------------------------------------- |
| up/down, j/k, pgup/pgdown | select a session                                           |
| o                         | sort by the next column                                    |
| O                         | reverse the sort order                                     |
| m                         | open the selected session's messages window                |
| t                         | go to the session's pane (inside tmux)                     |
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

## Web page

`reeve web` serves a page with your tmux sessions and their windows, in tmux's order. Under each window you see the panes
that run Claude Code or Codex, with their state, title, the start of the last message and its age. Without a message, the
age is the time since anything last happened in the window. On top, the page shows how much of the 5-hour and the weekly
limit of each agent is used.

- Select a tmux session to fold it. It still shows how many of its agents wait or work. Your browser remembers which
  sessions are folded.
- Select a window to see its panes without an agent, with their command and directory.
- Type in the filter to see only the windows with that text in their name or in the title of an agent.
- If an agent waits for you, a button shows how many do. Select it to see only those agents.

The list is updated every 3 seconds while it is visible and no text in it is selected.

Open a pane to read the last 30 messages of its agent's conversation, or switch to the agent's screen. The screen shows
by itself while the agent waits for your answer, and if Reeve doesn't know which conversation the pane shows. For Codex,
Reeve needs the conversation's ID in the [terminal title](#terminal-title).

Replies are rendered as Markdown. Images in them are links, and links to anything but web and mail addresses are plain
text. The page of a pane is updated every second while it is visible and no text on it is selected. Without an agent, a
pane shows only its directory and whether its shell is idle or which program runs. Tabs lead to the other panes of the
window.

Above a conversation you see its model, its effort and how much of its context is used, as the agent itself calculates it.
Shares from 80% on are highlighted.

### Status line of Claude Code

Codex writes its limits and the size of its context to its transcripts. Claude Code gives them only to its
[status line](https://code.claude.com/docs/en/statusline), so let Reeve run as your status line. Set this in
`~/.claude/settings.json`, and in the settings of each other profile:

```
"statusLine": { "type": "command", "command": "reeve statusline" }
```

If you already have a status line, put its command after `reeve statusline`. Reeve runs it with the same input and passes
on its output and exit code:

```
"statusLine": { "type": "command", "command": "reeve statusline ~/.claude/statusline.sh" }
```

Reeve starts the command without a shell. Put a pipe or several commands into a script, or into `sh -c '...'`. A script
needs a first line such as `#!/bin/sh`. Without a command, Reeve prints nothing.

For each session, Reeve stores the model, the effort, the used share of the context and your limits in
`~/.local/state/reeve/statusline`, or under `XDG_STATE_HOME` if that is set. The name of the file has the session's ID.
Reeve stores nothing else of the input. When a session is stored for the first time, files that were last changed more
than 8 days ago are deleted. If you stop using Reeve as your status line, delete the directory, as the page would go on
showing the old values.

- Without this data, the page shows the model, the effort and the tokens in the context from the transcript, and no limits
  of Claude Code.
- A limit shows no value after its reset until a session reports a new one.

### Send prompts and stop agents

Below the conversation or the screen, you can write a prompt to the agent:

- **Send** puts your text into the agent's prompt in tmux and presses Enter. An agent that is still working gets it as in
  the terminal: it queues the message or takes it into its work.
- **Stop** presses Escape, which stops the agent's work or closes its dialog. The page then shows the screen.
- **Up**, **Down** and **Enter** are there on the screen. They answer the agent's questions and approvals, as in the
  terminal. If the prompt already had a text, for example one you started in the terminal, Send adds yours on a new line,
  and Enter sends both.
- **Paste anyway** appears if Send didn't recognise the prompt on the screen, for example while a subagent of Claude
  Code is open. It puts your text where the cursor is. Check the screen, then press Enter. It needs tmux 3.7 or later.
- **Answer** replaces all of these below the conversation while the agent waits for an answer. It leads to the screen.
  The prompt box is hidden until you have answered.
- **Insert** takes the place of Send when you select the row for an answer of your own: `Type something else` in Claude
  Code, and `Other` or `None of the above` in Codex. A question of Codex without choices has it right away. Insert puts
  your text into the question. Check it, then press Enter.
- **Open the question** appears if Codex shows its question only as a line above the prompt.

**Send** puts nothing into the pane, and says why, in these cases:

- The screen shows something else than the prompt of the conversation, such as a dialog, a list or a subagent. Subagents
  of Codex take no messages at all.
- The agent's prompt already has a text, and the cursor is not at its end.
- The pane has another agent or another conversation than your page showed. If Reeve doesn't know the conversation, it
  sends the text to the one on the screen.
- The pane passes its input on to others (`synchronize-panes`).

Send presses Enter by itself only if the prompt was empty and shows your text within half a second. Otherwise the page
shows the screen and tells you what to do.

The Enter button acts only on what the page shows:

- If the prompt or the question is another one by now, or another answer is selected, Reeve doesn't press Enter, and the
  page shows the new screen. Where Reeve recognises neither a prompt nor a question, any change on the screen counts, so
  Enter usually works only once the agent has stopped. This also holds when Codex asks to edit files, as it shows the
  edits above the question.
- For half a second after the question, the selected answer or the text in the prompt has changed on the page, Enter does
  nothing, so that a double tap can't answer the next question too.
- If the screen doesn't change after a key, Reeve refuses Enter for up to 10 seconds, as the agent may still be about to
  act on that key. Where it recognises neither a prompt nor a question, it always refuses a second Enter for 2 seconds.

A question that is longer than the pane is cut off on the page too, so you may see only the end of a long command.

In one case Enter can go wrong: if a dialog appears in the few hundredths of a second between Reeve's last look and
Enter, Enter confirms the answer that the dialog has preselected.

Insert puts nothing into the pane if another question or another row is selected by now. If Reeve doesn't recognise the
row, for example in a very narrow pane, there is no box. Stop then cancels the question, and you can send your answer as a
prompt. A question of Codex can need a second Stop, as the first one only clears open notes or collapses the question.

Your browser keeps an unsent prompt for each conversation, also after you close the page. An answer that you have not
inserted stays with its question, and moves to the prompt box once the agent no longer waits. Reeve logs which pane got a
text or a key, never the text.

### Start and close agents

If the shell of a pane is idle, **Start Claude** and **Start Codex** start an agent in it. Reeve presses Ctrl-C to clear a
half-typed line, waits for the prompt, then types the command and presses Enter. It types nothing if the shell is busy or in
another directory than your page showed. Only shells that edit their command line count, such as bash, zsh and fish.

- A shell that waits in `read -e` or `read -n`, or in fish in any `read`, looks idle too. It loses that input.
- If Ctrl-C doesn't interrupt in your shell (`stty intr`), a half-typed line stays, and the agent's command is added to it.
- The agent can first ask whether you trust the directory. Answer it on its screen.

These are the default commands:

```
claude
codex --no-daemon -c 'tui.terminal_title=["activity","thread-name","project-name","thread-id"]'
```

`-claude` and `-codex` set others, which can be aliases of your shell. If an agent's program is not in the `PATH` of Reeve,
its button is missing unless you set its command.

**Close** asks first, then ends the agent with SIGTERM. The shell is back, and you can resume the conversation later. An
agent started without a shell can take its pane with it. Closing Codex can also stop other conversations in it, such as
one that you left with `/new`. If its daemon keeps the conversation, Codex may go on working in the background, and the page
says so. The browser drops the unsent text of a closed agent.

### Start the page

```
reeve web -local
```

Then open <http://127.0.0.1:7433>. `-listen` sets another loopback address or port.

**With `-local`, the page has no sign-in.** Reeve therefore listens only on this computer:

- Everyone who uses this computer, and every program on it, can open the page, read your conversations and the screens of
  your agents, send prompts to them, and start and close agents. An agent can run commands as you.
- Never put a reverse proxy or a public tunnel before it. Reeve refuses requests that a proxy has marked, but not every
  proxy marks them.
- To open the page from another computer, forward the port over SSH: `ssh -L 127.0.0.1:7433:127.0.0.1:7433 <host>`.
  To open it from a phone, [use a sign-in](#sign-in-from-anywhere).

It needs tmux in `PATH`, and `claude` to list Claude Code sessions. Codex sessions are listed without `codex`. A service
often has a shorter `PATH` than your shell, so Reeve logs at its start where it found each program. The oldest tmux version tested is 3.6.

Reeve reads the sessions only when a page asks for them, at most once every 2 seconds. Send, Stop and Close ask Claude
Code for its sessions again.

### Sign in from anywhere

With `-url`, the page is for the internet, and every browser has to sign in with a passkey. Reeve has no TLS of its own, so
it needs a reverse proxy that serves the address over HTTPS, passes requests on to Reeve and keeps their `Host` header:

```
reeve web -url https://reeve.example.com
```

- **Give it a host name of its own.** Browsers send the cookie of the sign-in to the HTTPS services on every port of a
  host, so another one there could use it.
- Run the proxy on the same computer, or connect it over an encrypted link. What it passes on to Reeve is not encrypted.

Then enrol each device. Any device that has passkeys and a recent browser works, such as a phone:

```
reeve enroll "my phone"
```

This prints a link. Open it on the device within 10 minutes. It works once, and a new link replaces it.

**Whoever signs in can use your agents, and an agent can run commands as you.**

- `reeve passkeys` lists the passkeys. `reeve revoke "my phone"` ends all sign-ins with that passkey at once.
- Passkeys are synced between your devices, for example by your Apple account. Whoever controls that account can sign in.
  If you lose a device, revoke every passkey that is synced to it.
- A sign-in lasts 12 hours, or until Reeve restarts. To end it earlier, use **Sign out** below the sessions.
- On a phone, you can add the page to the home screen. On an iPhone, sign in there again.
- A passkey belongs to the host in the address. If that changes, revoke the old passkeys and enrol each
  device again.

Until a browser has signed in, Reeve shows it only the pages to sign in and to create a passkey. They don't say that this
is Reeve. Reeve logs sign-ins, refused attempts and enrolments.

The passkeys are in `~/.local/state/reeve/passkeys.json`, or under `XDG_STATE_HOME` if that is set. The file has no
secrets. Reeve refuses it if its permissions let other users change it. It does not see the access control lists of macOS.

## Session sources

### Claude Code

Reeve runs `claude agents --json` for each config, so `claude` must be on `PATH` to list Claude Code sessions. Without
it, Reeve lists only Codex sessions.
It checks `~/.claude`, `CLAUDE_CONFIG_DIR` and every `~/.claude-*` directory with a `sessions` or `jobs` directory.
The source column shows the profile, for example `claude` or `claude-work`. For other locations, set
`REEVE_CLAUDE_CONFIG_DIRS` to a colon-separated list of paths.

```
REEVE_CLAUDE_CONFIG_DIRS="$HOME/config/team:$HOME/config/personal" reeve
```

Reeve reads transcripts and runs commands in the selected session's config.
Before stopping or removing a session, check the profile path above the confirmation.
Reeve queries profiles in parallel. If a query fails or takes over 3 seconds, its sessions stay visible with
state `unknown`. You can still read their last messages and go to their last known panes. You can stop them again when
the profile refreshes successfully. Codex sessions stay visible in the same way.

- The title and last messages are read from the end of the session's transcript,
  `projects/*/<session id>.jsonl`. The title is the latest one Claude Code generated for the conversation
  (its `ai-title` records), the same one the Mac notifications show. A session has no title until Claude Code writes
  the first one. Tool calls and results, subagent messages and
  harness-injected messages (slash-command output, interrupt notices, task notifications, reminders) are not counted as
  messages. A session whose transcript has been deleted shows no title or messages.
- The age is the time since the session started, as `claude agents` reports it.
- A session that waits for you shows why, for example `waiting: permission prompt`.
- An interactive session's tmux pane is the one whose terminal its process has. If you suspend a session and start
  another agent in the same pane, the pane belongs to that agent. When the app itself runs in tmux, going to a pane runs
  `tmux switch-client -t <pane>`. Background sessions have no pane. Inside tmux, press `t` for the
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
under `~/.codex/sessions`. Set `CODEX_HOME` to use a different Codex directory. Saved conversations and subagents are
omitted. A new conversation has no transcript yet and is listed only if its tmux pane is known. On Linux, Reeve reads
`/proc/locks` to identify active writers. On Btrfs it also checks the writer's open file in `/proc` to distinguish snapshots.

The kind identifies the client, such as `cli` or `exec`. The name is the last eight characters of the thread ID.
The title comes from `session_index.jsonl`. Age is measured from the start of the conversation, including time before
a resume. The directory reflects the latest thread settings or turn. The messages window reads completed user and
assistant items. After you go back to an earlier message, it leaves out what came after that message. The terminal UI
can't stop Codex sessions.

The latest turn determines whether a session is `busy` or `idle`. Codex doesn't record approvals, so Reeve reads them,
and open questions, from the screen of the session's pane: `waiting: permission prompt` or `waiting: input needed`.
Without a known pane, a waiting session shows as `busy`.

#### Terminal title

To find the tmux pane of a Codex conversation, Reeve needs its ID in the terminal title. Add `thread-id` to the title in
`~/.codex/config.toml`, for example:

```
[tui]
terminal_title = ["activity", "thread-name", "project-name", "thread-id"]
```

This also works for sessions of the Codex daemon. While you have a side chat open, the pane belongs to the side chat.
While you look at a subagent, or if another Codex is suspended in the same pane, the pane belongs to no conversation.

## Development

```
make build    # bin/reeve, a static binary
make test
make lint     # golangci-lint, fixing what it can
make install  # copies bin/reeve to ~/.local/bin
```

Cross-compile for a Mac with `GOOS=darwin GOARCH=arm64 make build`. `pre-commit install` sets up the hooks in
`.pre-commit-config.yaml`.

`web/static/htmx.min.js` is htmx 4.0.2, unchanged from `dist/htmx.min.js` of the npm package
[`htmx.org`](https://www.npmjs.com/package/htmx.org/v/4.0.2). Its licence is Zero-Clause BSD.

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
