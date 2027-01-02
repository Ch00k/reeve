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
8. [Dictate prompts](#dictate-prompts)

If something fails, see [Problems](#problems).

## Install Reeve

You need:

- Linux or macOS, on amd64 or arm64
- Claude Code, Codex or both
- for the web page, [tmux](https://github.com/tmux/tmux/wiki/Installing). The oldest version tested is 3.6. One button,
  Paste anyway, needs 3.7. `tmux -V` prints yours.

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

The page shows the windows of tmux and the agents in them. If you don't use tmux yet, start a session in a terminal:

```
tmux new -s work
```

Start `claude` or `codex` in it, or leave it at the shell's prompt and start one from the page: select the window, then
the pane, then **Start Claude** or **Start Codex**.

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

If it ends with "address already in use", another program has the port. Set another one:

```
reeve web -local -listen 127.0.0.1:7500
```

Then add `-listen` to every `reeve web` in this guide, also in the service, and replace 7433 in the addresses.

### Name your projects directories

`-projects` names a directory whose subdirectories are your projects. Repeat it if you have several:

```
reeve web -local -projects ~/projects/personal -projects ~/projects/work
```

When Reeve starts, it makes a tmux session for each of them, here `reeve-personal` and `reeve-work`, and always
`reeve-tmp` for temporary projects, in `/tmp`. Each has one window, which Reeve leaves to you. Sessions that it made
earlier stay as they are. On the page, **New agent** lists your projects and [starts agents](web-page.md#new-agents) in
new windows of these sessions.

- In the name of a session, Reeve replaces all characters but letters with their accents and vowel signs, digits, `-`
  and `_` by `_`. It doesn't start if two directories would get the same session.
- If no tmux server runs, Reeve starts one through your login shell. So the programs in tmux have what your startup
  files set, also if Reeve runs as a service. This works with bash, zsh and fish. With another shell, start a tmux
  session yourself before Reeve.

### Who can use the page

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
`~/.claude/settings.json`. If you use other profiles with `CLAUDE_CONFIG_DIR`, add it to the `settings.json` of each:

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
needs a first line such as `#!/bin/sh`, and `chmod +x`. Without a command, Reeve prints nothing, so the status line
stays empty.

After Claude Code's next answer, the web page shows the share of the context above the conversation. If it is missing,
restart the session. Your limits are at the top of the list of sessions, if Claude Code reports any for your account.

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

If it prints an alias, use the directory of the program that the alias runs.

First stop the `reeve web` in your terminal, as both use the same port.

If no tmux server runs, Reeve starts one, which then belongs to the service. `KillMode=process` and
`AbandonProcessGroup` in the examples keep it and all agents in it running when the service stops or restarts. If your
service file lacks the line, add it before you upgrade Reeve.

Add [`-projects`](#name-your-projects-directories) with your own directories to the examples. With systemd, write `%h`
in place of `~`. With launchd, write the whole path, and the option and the path as two strings.

Use the examples as they are to see the page on this computer. For your phone, replace `-local` with
`-url=https://reeve.example.com`, with your own host name from the [next part](#open-the-web-page-from-your-phone).

If you set `TMUX_TMPDIR`, `XDG_STATE_HOME`, `CLAUDE_CONFIG_DIR`, `REEVE_CLAUDE_CONFIG_DIRS` or `CODEX_HOME` for your
shell, set the same values in the service.

### Linux with systemd

Create the directory with `mkdir -p ~/.config/systemd/user`, and save this in it as `reeve.service`. `%h` is your home
directory. Put the path of `reeve` in `ExecStart`, and every directory that the command above printed in `PATH`.

```ini
[Unit]
Description=Reeve web page

[Service]
Environment=PATH=%h/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ExecStart=%h/.local/bin/reeve web -local
Restart=on-failure
KillMode=process

[Install]
WantedBy=default.target
```

Start it, and keep it running while you are not logged in:

```
systemctl --user daemon-reload
systemctl --user enable --now reeve
loginctl enable-linger
```

Read its log with `journalctl --user -u reeve`. Once Reeve runs, it has a line with "listening on". After an upgrade,
run `systemctl --user restart reeve`. After a change to the service file, run `systemctl --user daemon-reload` first.

### macOS with launchd

**Nobody has tried this example yet.** Create the directory with `mkdir -p ~/Library/LaunchAgents`, and save this in it
as `com.example.reeve.plist`. Replace `/Users/you` with your home directory, as launchd knows neither `~` nor `$HOME`.
Put the path of `reeve` in `ProgramArguments`, and every directory that the command above printed in `PATH`.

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
    <string>/Users/you/.local/bin:/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>AbandonProcessGroup</key>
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

The log is in the file under `StandardErrorPath`. Once Reeve runs, it has a line with "listening on". This stops it:

```
launchctl bootout gui/$(id -u)/com.example.reeve
```

After an upgrade or a change to the file, stop it and start it again.

## Open the web page from your phone

With `-url`, every browser has to sign in with a passkey, and the page can be on the internet. **Whoever signs in can
use your agents, and an agent can run commands as you.** [The security model](design.md#security-model) says what
protects the page and what doesn't.

You need:

- a computer that your phone can reach, in the same network, over a VPN or over the internet. For a computer at home
  and the internet, forward the ports of the proxy in your router, or use a tunnel that keeps the `Host` header.
- a domain, and in it a host name of its own for Reeve, such as `reeve.example.com`. Browsers send the cookie of
  the sign-in to the HTTPS services on every port of a host, so another service there could use it.
- a reverse proxy, as Reeve has no TLS of its own

### 1. Start Reeve with the address

Stop `reeve web -local`, then run this:

```
reeve web -url https://reeve.example.com
```

In a service, replace `-local` with `-url=https://reeve.example.com` instead, and restart it as
[with systemd](#linux-with-systemd) or [with launchd](#macos-with-launchd) after a change to its file.

### 2. Set up the proxy

Any reverse proxy works that:

- serves the address over HTTPS, with a certificate that browsers accept
- passes all requests on to `127.0.0.1:7433`, or to the address that you set with `-listen`
- keeps their `Host` header. Some proxies replace it unless you tell them not to. nginx needs
  `proxy_set_header Host $host;`, or `$host:8443` if the address in `-url` has the port 8443.

Run it on the same computer, or connect it over an encrypted link: what it passes on to Reeve is not encrypted. Whoever
runs the proxy can read everything and act as you. This includes the provider of a tunnel that ends the TLS there.

[Caddy](https://caddyserver.com/docs/install) gets and renews the certificate itself, and keeps the `Host` header. For
that, the DNS records of the host name have to lead to this computer, and its ports 80 and 443 have to be open to the
internet. This is all it needs in its `Caddyfile`, which the Linux packages have at `/etc/caddy/Caddyfile`:

```
reeve.example.com {
	reverse_proxy 127.0.0.1:7433
}
```

Load the change, with these packages by `sudo systemctl reload caddy`. If Caddy doesn't run yet, start it with
`sudo systemctl enable --now caddy`.

Don't open port 7433 to the internet. Certificates are listed publicly, so expect strangers to find the host name. What
keeps them out is the sign-in.

Once the proxy runs, check the address from another computer:

```
curl -si https://reeve.example.com
```

The answer has the status 303 and `Location: /sign-in`.

### 3. Enrol your phone

Keep Reeve running. On the same computer, as the same user:

```
reeve enroll "my phone"
```

This prints a link. Open it on the phone within 10 minutes and create the passkey. Then sign in. The link works once,
and a new link replaces it. Whoever has the link can enrol a passkey, so don't send it where others can read it.

`reeve passkeys` then lists the phone. If someone else has seen the link before you used it, run `reeve enroll` at once
with another name, which ends the old link. If the list has the old name, revoke it: whoever used the old link has a
passkey with that name.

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

## Dictate prompts

With an API key of [OpenRouter](https://openrouter.ai), the page of a pane has a microphone button that
[records a prompt and turns it into text](web-page.md#dictate). This is off unless you turn it on. Your recordings go to
OpenRouter and to the provider of the model.

The browser gives the microphone only to pages over HTTPS or on `localhost` and loopback addresses, so the address that
you set up above works.

### Turn it on

1. Create an API key at <https://openrouter.ai/settings/keys>, and give it a spending limit. Whoever gets the key can
   use up no more than that.
2. Save only the key, without a name or quotes, in a file that only you can read:

   ```
   mkdir -p ~/.local/share/reeve
   install -m 600 /dev/null ~/.local/share/reeve/openrouter-key
   cat > ~/.local/share/reeve/openrouter-key
   ```

   Paste the key, press Enter, then Ctrl-D.

3. Add `-voice-key` with the path of the file to your `reeve web`, for example:

   ```
   reeve web -local -voice-key ~/.local/share/reeve/openrouter-key
   ```

   In a systemd service, write `%h` in place of `~`. With launchd, write the whole path.

Reeve reads the key when it starts, so restart it after you change the file. It doesn't start if the file is missing or
empty, or if its mode lets other users read it.

`-voice-model` chooses the model:

| Model                                    | Price per hour of speech | Good to know                       |
| ---------------------------------------- | ------------------------ | ---------------------------------- |
| `microsoft/mai-transcribe-2.5` (default) | about $0.10              | a preview, so its price can change |
| `elevenlabs/scribe-v3`                   | about $0.28 with hints   | slower with recordings of minutes  |

Both are set to English. In a test in January 2027 with twelve prompts and 66 technical terms, the default got 53 of
them right, and 64 with hints. Scribe got 48, and 60 to 62 with hints.

### Write hints

Names of your project, its commands, files and tools come out right much more often if the model expects them. List them
in `.reeve/hints` in the directory of the project, one per line:

```
Reeve
tmux pane
htmx
web_pane.go
make release-patch
```

- Reeve looks in the directory of the pane, then in each parent directory up to your home directory, and uses only the
  first file that it finds. So a file in a parent directory can serve several projects. Outside your home directory, it
  looks only in the directory of the pane.
- Write each name as you want to read it. Take the names that are special to the project, not common words.
- Keep the list short, at most about 150 names. The default model got worse with 240 and more. Reeve takes the
  first 200.
- Reeve skips lines over 50 characters. For Scribe, it also skips those with more than four spaces or with one of
  `< > { } [ ] \`.
- Reeve reads the file for every recording, so a change needs no restart.
- The file goes to OpenRouter with each recording, so put nothing secret into it. Neither it nor `.reeve` can be a
  symbolic link.

### Check your proxy

A recording of 5 minutes has about 2.5 MB, in some browsers more. Reeve takes up to 10 MB. Caddy passes that on as it
is. nginx refuses more than 1 MB unless you allow it:

```
client_max_body_size 10m;
```

If your proxy limits how long an answer may take, allow more than a minute. nginx needs `proxy_read_timeout 75s;` for
that.

## Problems

| What you see                                                | What to do                                                                                                                                                                                                    |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| "address already in use"                                    | Stop the other `reeve web`, or set another port with `-listen`.                                                                                                                                               |
| "No tmux session is running."                               | Restart Reeve, which makes its own sessions. If that fails, its log has the reason.                                                                                                                           |
| The page shows only sessions that start with `reeve-`       | If you set `TMUX_TMPDIR`, give Reeve the same value and restart it. The tmux server that it started without the value runs on. `env -u TMUX TMUX_TMPDIR=/tmp tmux -N attach` opens it.                        |
| "start tmux through ..." in the log                         | Your login shell or tmux failed, or both together took longer than 15 seconds. The line has the error and what they printed. Correct it, or start a tmux session yourself, then restart Reeve.                |
| "Reeve did not make the tmux session ..." in the log        | Rename the session with `tmux rename-session`, then restart Reeve.                                                                                                                                            |
| "tmux was not found in the PATH of this server."            | Add its directory to the `PATH` of the service. The same goes for Claude Code and Codex.                                                                                                                      |
| The page has no Start Claude or Start Codex                 | Select the window, then the pane. If they are missing there, the pane is not at a shell's prompt, or the agent is not in Reeve's `PATH`.                                                                      |
| A Codex pane shows only its screen                          | [Add the ID to the terminal title](#terminal-title-of-codex).                                                                                                                                                 |
| "This server does not serve the host of this request."      | The proxy replaces the `Host` header, or the address is not the one in `-url`.                                                                                                                                |
| "Without sign-in, this server does not answer a proxy."     | Reeve runs with `-local`. Behind a proxy, use `-url`.                                                                                                                                                         |
| "the public address is not known yet"                       | Start `reeve web -url` before `reeve enroll`, as the same user and with the same `XDG_STATE_HOME`.                                                                                                            |
| "other users can write to ..., so its passkeys don't count" | Stop Reeve and run `chmod go-w` with the path in the message. If someone else could have changed `passkeys.json`, delete it. Start `reeve web -url` again. If you deleted the file, enrol your devices again. |
| "This passkey was not accepted."                            | The log of Reeve has the reason. If it is "User verification required", the device did not check that it is you. For a security key, set a FIDO2 PIN, then try again.                                         |
| The page of a pane has no microphone button                 | Start Reeve with `-voice-key`. Open the page over HTTPS or on `localhost`. The browser also has to be able to record AAC or Ogg Opus: Chromium on Linux can't, Firefox can.                                   |
| "The microphone is blocked."                                | Allow the microphone for the site in the settings of the browser, then reload the page. On an iPhone, this is under Settings > Apps > Safari > Microphone.                                                    |
| "The server did not transcribe the recording (status 413)." | The proxy refuses large requests. [Allow 10 MB](#check-your-proxy). Reeve itself takes no more than that.                                                                                                                                           |
| "OpenRouter could not transcribe the recording."            | Try again. If it stays, the log of Reeve has the status of OpenRouter's answer, or why there was none.                                                                                                                        |
