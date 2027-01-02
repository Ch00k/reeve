# reeve

See what your Claude Code and Codex sessions do, and steer them, on Linux and macOS:

- a **terminal UI** that lists the sessions that run on this computer
- a **[web page](#web-page)** for the agents in tmux, made for a phone: read their conversations, send prompts, answer their
  questions, and start and close agents

## Installation

On Linux or macOS, amd64 or arm64, this downloads the latest release binary into the first writable directory on `PATH`
out of `~/.local/bin`, `~/bin` and `/usr/local/bin`, and checks it against the release's `SHA256SUMS`. Running it again
upgrades.

```
curl -fsSL https://raw.githubusercontent.com/Ch00k/reeve/main/install.sh | sh
```

Alternatively, with Go installed:

```
go install github.com/Ch00k/reeve@latest
```

## Terminal UI

```
reeve [-messages N]
```

`-messages` sets how many of a session's last messages the messages window shows (3 by default). `reeve -version` prints
the version.

The table shows each session's kind, state, source, name, working directory, title and age. Sort by any column, youngest
first by default. In narrow terminals, the table keeps the source and name visible. Open a session's last messages to
read replies rendered as Markdown, or switch to its tmux pane. You can also stop Claude Code sessions.
The list refreshes every 3 seconds.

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

To go to the pane of a Codex session, Reeve needs [its ID in the terminal title](docs/setup.md#terminal-title-of-codex).
[Where Reeve finds sessions](docs/sessions.md) says which profiles of Claude Code it lists, how to add others, and what
happens when you stop a session.

## Web page

With tmux installed, run:

```
reeve web -local
```

Then open <http://127.0.0.1:7433>. **This page has no sign-in.** Everyone who uses this computer, and every program on it, can
use it to run commands as you. Never put a reverse proxy or a public tunnel before it.

For your phone, Reeve can require a sign-in with a passkey. It then runs behind a reverse proxy of yours that serves it
over HTTPS:

```
reeve web -url https://reeve.example.com
```

While it runs, this prints a link that creates a passkey on your phone:

```
reeve enroll "my phone"
```

[Set up Reeve](docs/setup.md) goes through all of it. These are the commands:

| Command                         | What it does                                                                     |
| ------------------------------- | -------------------------------------------------------------------------------- |
| `reeve web -local`              | serve the page on this computer only, without sign-in                            |
| `reeve web -url ADDRESS`        | serve it behind a proxy at this address, with passkey sign-in                    |
| `reeve enroll NAME`             | print a link that creates a passkey on a device                                  |
| `reeve passkeys`                | list the passkeys                                                                |
| `reeve revoke NAME`             | remove a passkey and end its sign-ins                                            |
| `reeve statusline [COMMAND...]` | store what Claude Code reports to its status line, then run your own status line |

`reeve web` also takes these options:

| Option               | What it does                                                                                                          |
| -------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `-listen ADDRESS`    | listen on another address than `127.0.0.1:7433`                                                                       |
| `-projects DIR`      | make a tmux session for the [projects in this directory](docs/setup.md#name-your-projects-directories). Repeatable    |
| `-claude COMMAND`    | start Claude Code with this command                                                                                   |
| `-codex COMMAND`     | start Codex with this command                                                                                         |
| `-voice-key FILE`    | turn on [dictation](docs/setup.md#dictate-prompts), with the [OpenRouter](https://openrouter.ai) API key in this file |
| `-voice-model MODEL` | transcribe with `microsoft/mai-transcribe-2.5` (default) or `elevenlabs/scribe-v3`                                    |

## Documents

- [Set up Reeve](docs/setup.md): from the installation to your phone, with examples for Caddy, systemd and launchd
- [The web page](docs/web-page.md): what it shows, and what each button does
- [Where Reeve finds sessions](docs/sessions.md): the sources of both agents
- [Design](docs/design.md): how the web page works, its security model, and the reasons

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

The fonts in `web/static` are under the SIL Open Font License, which is in `fonts-license.txt` there:

- IBM Plex Sans Condensed is unchanged from `fonts/complete/woff2` of the npm package
  [`@ibm/plex-sans-condensed`](https://www.npmjs.com/package/@ibm/plex-sans-condensed/v/3.0.0) 3.0.0.
- Iosevka Fixed is from `PkgWebFont-IosevkaFixed` of
  [Iosevka 34.10.0](https://github.com/be5invis/Iosevka/releases/tag/v34.10.0), with only the characters that text and
  terminals need. This makes it:

  ```
  pyftsubset IosevkaFixed-Regular.woff2 --flavor=woff2 --output-file=web/static/iosevka-fixed-regular.woff2 \
    --layout-features=ccmp,mark,mkmk --name-IDs='*' \
    --unicodes=U+0020-024F,U+02B0-036F,U+0370-03FF,U+0400-052F,U+1E00-1EFF,U+2000-206F,U+2070-209F,U+20A0-20BF,U+2100-214F,U+2190-23FF,U+2460-24FF,U+2500-27BF,U+27F0-27FF,U+2800-28FF,U+2B00-2BFF
  ```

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

## Licence

[MIT](LICENSE)
