# Set up Reeve

This guide goes from the installation to the web page on your computer, and then to the web page on your phone. Each
part works without the ones after it.

1. [Install Reeve](#install-reeve)
2. [Open the web page on your computer](#open-the-web-page-on-your-computer)
3. [Let Claude Code report its limits](#status-line-of-claude-code)
4. [Let Codex name its conversation](#terminal-title-of-codex)
5. [Run the web page as a service](#run-the-web-page-as-a-service)
6. [Open the web page from your phone](#open-the-web-page-from-your-phone)
7. [List and revoke passkeys](#list-and-revoke-passkeys)

If something fails, see [Problems](#problems).

## Install Reeve

You need:

- Linux or macOS, on amd64 or arm64
- Claude Code, Codex or both
- for the web page, [tmux](https://github.com/tmux/tmux/wiki/Installing). The oldest version tested is 3.6. One button,
  Paste anyway, needs 3.7.

Download the latest release:

```
curl -fsSL https://raw.githubusercontent.com/Ch00k/reeve/main/install.sh | sh
```

The script installs `reeve` into the first of `~/.local/bin`, `~/bin` and `/usr/local/bin` that is in your `PATH` and
that you can write to. It checks the download against the `SHA256SUMS` of the release. To upgrade, run it again.

There are two other ways:

- With Go: `go install github.com/Ch00k/reeve@latest`
- With a binary for your system, such as `reeve-linux-amd64`: make it executable with `chmod +x`, and move it to a
  directory in your `PATH` under the name `reeve`.

`reeve` alone opens the terminal UI, which lists your running sessions. Press `q` to leave it.

## Open the web page on your computer

The page shows agents that run in tmux. If you don't use tmux yet, start a session in a terminal:

```
tmux new -s work
```

Start `claude` or `codex` in it, or leave it at the shell's prompt and start one from the page.

In another terminal, run:

```
reeve web -local
```

If this opens the terminal UI, your Reeve has no web page yet: upgrade it. Otherwise it logs where it found tmux, Claude
Code and Codex, and the address:

```
found tmux: /usr/bin/tmux
found claude: /home/you/.local/bin/claude
exec: "codex": executable file not found in $PATH
listening on http://127.0.0.1:7433 for this computer, without sign-in
```

A missing agent is no problem if you don't use it. Open <http://127.0.0.1:7433>. [The web page](web-page.md) says what
you can do there. Ctrl-C stops Reeve. Your agents run on.

If the port is taken, set another one, such as `-listen 127.0.0.1:7500`.

**This page has no sign-in:**

- Everyone who uses this computer, and every program on it, can open the page, read your conversations and the screens
  of your agents, send prompts to them, and start and close agents. An agent can run commands as you.
- **Never put a reverse proxy or a public tunnel before `reeve web -local`.** Reeve refuses requests that a proxy has
  marked, but not every proxy marks them. For a proxy, use [`-url`](#open-the-web-page-from-your-phone).

To open the page from another computer, forward the port over SSH. Run this there, with the name of the computer that
runs Reeve, and then open <http://127.0.0.1:7433> there too:

```
ssh -L 127.0.0.1:7433:127.0.0.1:7433 my-server
```

## Status line of Claude Code

Claude Code tells only its [status line](https://code.claude.com/docs/en/statusline) how much of your limits is used and
how full the context is. To see both on the web page, let Reeve run as the status line. Add this to
`~/.claude/settings.json`, and to the settings of each other profile:

```json
{
  "statusLine": { "type": "command", "command": "reeve statusline" }
}
```

If you already have a status line, put its command after `reeve statusline`. Reeve runs it with the same input and
passes on its output and exit code:

```json
{
  "statusLine": { "type": "command", "command": "reeve statusline ~/.claude/statusline.sh" }
}
```

Reeve starts the command without a shell. Put a pipe or several commands into a script, or into `sh -c '...'`. A script
needs a first line such as `#!/bin/sh`. Without a command, Reeve prints nothing, so the status line stays empty.

For each session, Reeve stores the model, the effort, the used share of the context and your limits in
`~/.local/state/reeve/statusline`, or under `XDG_STATE_HOME` if that is set. Claude Code and the web page need the same
value of that variable. The name of each file has the session's ID. Reeve stores nothing else of what it gets. When it
stores a session for the first time, it deletes files that were last changed more than 8 days ago.

If you stop using Reeve as your status line, delete the directory. The page would go on showing the old values.

## Terminal title of Codex

To find out which conversation a tmux pane shows, Reeve needs its ID in the terminal title. Codex sessions that you
start from the web page have it, unless you set your own command with `-codex`. For all others, add `thread-id` to the
title in `~/.codex/config.toml`, for example:

```toml
[tui]
terminal_title = ["activity", "thread-name", "project-name", "thread-id"]
```

Restart the sessions that are open. Without the ID, the web page shows only the screen of a Codex session, and the
terminal UI can't go to its pane.

## Run the web page as a service

You don't need a service: `reeve web` also runs in a terminal. A service starts it again after a restart of the
computer.

A service often has a shorter `PATH` than your shell. Reeve needs the directories of `tmux`, `claude` and `codex` in it.
This prints where they are:

```
command -v reeve tmux claude codex
```

Use the examples as they are to see the page on this computer. For your phone, replace `-local` with
`-url=https://reeve.example.com`, with your own host name from the [next part](#open-the-web-page-from-your-phone).

If you set `TMUX_TMPDIR`, `XDG_STATE_HOME`, `CLAUDE_CONFIG_DIR`, `REEVE_CLAUDE_CONFIG_DIRS` or `CODEX_HOME` for your
shell, set the same values in the service.

### Linux with systemd

Save this as `~/.config/systemd/user/reeve.service`. `%h` is your home directory. Change the two paths if the command
above printed other directories.

```ini
[Unit]
Description=Reeve web page

[Service]
Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=%h/.local/bin/reeve web -local
Restart=on-failure

[Install]
WantedBy=default.target
```

Start it, and keep it running while you are not logged in:

```
systemctl --user daemon-reload
systemctl --user enable --now reeve
loginctl enable-linger
```

Read its log with `journalctl --user -u reeve`. After an upgrade, run `systemctl --user restart reeve`. After a change
to the service file, run `systemctl --user daemon-reload` first.

### macOS with launchd

**Nobody has tried this example yet.** Save it as `~/Library/LaunchAgents/com.example.reeve.plist`. Replace `/Users/you`
with your home directory, as launchd knows neither `~` nor `$HOME`. Change the path of `reeve` and the `PATH` if the
command above printed other directories.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.example.reeve</string>
  <key>ProgramArguments</key>
  <array>
    <string>/Users/you/.local/bin/reeve</string>
    <string>web</string>
    <string>-local</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/Users/you/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardErrorPath</key>
  <string>/Users/you/Library/Logs/reeve.log</string>
</dict>
</plist>
```

Start it. It runs while you are logged in:

```
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.example.reeve.plist
```

The log is in the file under `StandardErrorPath`. To stop it, for example before you change the file:

```
launchctl bootout gui/$(id -u)/com.example.reeve
```

## Open the web page from your phone

With `-url`, every browser has to sign in with a passkey, and the page can be on the internet. **Whoever signs in can
use your agents, and an agent can run commands as you.** [The security model](design.md#security-model) says what
protects the page and what doesn't.

You need:

- a host name of its own for Reeve, such as `reeve.example.com`. Browsers send the cookie of the sign-in to the HTTPS
  services on every port of a host, so another service there could use it.
- a reverse proxy, as Reeve has no TLS of its own

### 1. Start Reeve with the address

Stop `reeve web -local`, then run this, or put the arguments into the service:

```
reeve web -url https://reeve.example.com
```

### 2. Set up the proxy

Any reverse proxy works that:

- serves the address over HTTPS, with a certificate that browsers accept
- passes all requests on to `127.0.0.1:7433`, or to the address that you set with `-listen`
- keeps their `Host` header. Some proxies replace it unless you tell them not to, nginx for example.

Run it on the same computer, or connect it over an encrypted link: what it passes on to Reeve is not encrypted. Whoever
runs the proxy can read everything and act as you. This includes the provider of a tunnel that ends the TLS there.

[Caddy](https://caddyserver.com/docs/install) gets and renews the certificate itself, and keeps the `Host` header. For
that, the DNS records of the host name have to lead to this computer, and its ports 80 and 443 have to be open to the
internet. This is all it needs in its `Caddyfile`:

```
reeve.example.com {
	reverse_proxy 127.0.0.1:7433
}
```

Don't open port 7433 to the internet. Certificates are listed publicly, so expect strangers to find the host name. What
keeps them out is the sign-in.

Once the proxy runs, check the address from another computer:

```
curl -si https://reeve.example.com
```

The answer has the status 303 and `Location: /sign-in`.

### 3. Enrol your phone

On the computer that runs Reeve, as the same user:

```
reeve enroll "my phone"
```

This prints a link. Open it on the phone within 10 minutes and create the passkey. Then sign in. The link works once,
and a new link replaces it. Whoever has the link can enrol a passkey, so don't send it where others can read it.

Any device with passkeys and a recent browser works. On an iPhone, this is Safari 18.4 or later. Devices that sync their
passkeys, for example through the same Apple account, need only one passkey.

You can add the page to the home screen. On an iPhone, sign in there again.

A sign-in lasts 12 hours, or until Reeve restarts. To end it earlier, use **Sign out** below the sessions.

## List and revoke passkeys

`reeve passkeys` lists the passkeys. This ends all sign-ins with a passkey at once and removes it:

```
reeve revoke "my phone"
```

- If you lose a device, revoke every passkey that is synced to it. Remove the device from the account that syncs your
  passkeys, and only then enrol your other devices again. Otherwise the lost device can get the new passkey too.
- Whoever controls the account that syncs your passkeys can sign in.
- A revoked passkey stays on the device. Delete it there too, or the device goes on offering it.
- A passkey belongs to the host name. If that changes, revoke the old passkeys and enrol your devices again.

Reeve keeps the passkeys in `~/.local/state/reeve/passkeys.json`, or under `XDG_STATE_HOME` if that is set. The file has
no secrets, and you need no backup. If it is lost, restart `reeve web -url`, as the file also has the public address.
Then enrol your devices again.

## Problems

| What you see                                                | What to do                                                                                                                                                           |
| ----------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| "No tmux session is running."                               | Start a tmux session as the same user. If you set `TMUX_TMPDIR`, Reeve needs the same value.                                                                         |
| "tmux was not found in the PATH of this server."            | Add its directory to the `PATH` of the service. The same goes for Claude Code and Codex.                                                                             |
| The page has no Start Claude or Start Codex                 | The pane is not at a shell's prompt, or the agent is not in Reeve's `PATH`.                                                                                          |
| A Codex pane shows only its screen                          | [Add the ID to the terminal title](#terminal-title-of-codex).                                                                                                        |
| "This server does not serve the host of this request."      | The proxy replaces the `Host` header, or the address is not the one in `-url`.                                                                                       |
| "Without sign-in, this server does not answer a proxy."     | Reeve runs with `-local`. Behind a proxy, use `-url`.                                                                                                                |
| "the public address is not known yet"                       | Start `reeve web -url` before `reeve enroll`, as the same user and with the same `XDG_STATE_HOME`.                                                                   |
| "other users can write to ..., so its passkeys don't count" | Run `chmod go-w` with the path in the message. If someone else could have changed `passkeys.json`, delete it, restart `reeve web -url` and enrol your devices again. |
