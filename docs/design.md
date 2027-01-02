# Design of the web page

`reeve web` shows the tmux sessions of one person, and steers the Claude Code and Codex agents in them from a browser,
also on a small phone. This document says how it works, what protects it, and why it is built this way. For its use, see
[the web page](web-page.md) and [the setup](setup.md).

## Overview

```mermaid
flowchart TB
    phone["Browser on your phone"]
    proxy["Reverse proxy<br>(ends the TLS)"]
    local["Browser on your computer"]
    commands["reeve enroll<br>reeve revoke"]
    passkeys[("Passkeys")]
    subgraph web["reeve web"]
        signin["Passkey sign-in"]
        pages["Pages and actions"]
    end
    tmux["tmux"]
    agents["Claude Code and Codex"]
    transcripts[("Transcripts")]
    usage[("Context and limits")]
    openrouter["OpenRouter<br>(only with -voice-key)"]

    phone -- "HTTPS" --> proxy
    proxy -- "-url" --> signin
    commands --> passkeys
    passkeys --> signin
    signin --> pages
    local -- "-local" --> pages
    pages -- "look, paste, press keys" --> tmux
    tmux --> agents
    agents --> transcripts
    agents -- "reeve statusline" --> usage
    transcripts --> pages
    usage --> pages
    pages -- "recordings and hints" --> openrouter
```

- **One program.** `reeve web` is a mode of the same binary as the terminal UI. It runs in the foreground, needs only
  tmux and an agent, and contains its pages and scripts.
- **tmux is in charge.** The page mirrors tmux's sessions, windows and panes. It resizes only windows that Reeve made.
  The agents belong to tmux, so they run on when Reeve stops. In a service, this needs
  [a setting](setup.md#run-the-web-page-as-a-service).
- **Reeve has sessions of its own in tmux**: one for each directory in `-projects`, and `reeve-tmp`. It makes those that
  are missing when it starts, and marks them with the option `@reeve-session`. It leaves alone a session with such a
  name but without the mark.
- **New agents start in windows of their own** in these sessions. Reeve marks the pane with the option `@reeve-pane`,
  which has the process of its shell and the ID of its window. The mark counts only while both are the same, so not
  after `respawn-pane` or once you have moved the pane to another window. Reeve then treats it like any other pane.
- **The server makes the pages.** They are HTML from Go templates. [htmx](https://htmx.org) replaces the parts that
  change.

## Reading

- **The conversation** comes from the transcripts that both agents write. [Where Reeve finds sessions](sessions.md) has
  the details.
- **The model, the effort, the context and the limits** of Codex are in its transcripts too. Claude Code gives the
  limits and the share of its context only to its status line, from which `reeve statusline` stores all four. Without
  that data, the model, the effort and the tokens in the context come from the transcript.
- **What Claude Code does** is the first tool call without a result in its last message in the transcript. Codex has
  none that says it in a few words.
- **The screen** comes from `tmux capture-pane`. It is the only source for an open question, and shows only while an
  agent is in the foreground.
- **The pane of a conversation** is found by the terminal of the process for Claude Code, and by the conversation's ID
  in the terminal title for Codex.
- **All requests share one list** of the panes and the sessions, which is used for 2 seconds. The page of a pane and the
  actions also read the current state of that pane. Reeve drops the list after it has made a window. Nothing is read
  while no page is visible. Each tmux command ends after 3 seconds. The start of a tmux server through the login shell
  can take 15 seconds.
- **The browser asks for updates**: every second for a pane and every 3 seconds for the list. The answer is empty if
  nothing has changed.

## Typing into a pane

The same key can send a prompt, approve a command or end a program, and the pane can change between your look and your
tap. Therefore:

- The page sends along which process and which conversation it showed. Reeve checks both again right before it types. If
  the page did not know the conversation, only the process counts. Up, Down, Stop and Cancel also go through if Claude
  Code can't say which conversation is open.
- Send and Insert put text only where Reeve recognises the agent's prompt or the row for an answer of your own. **Paste
  anyway** is the exception: it pastes at the cursor, without Enter, and only if the program there takes bracketed
  paste.
- Control characters are removed, except tabs and line breaks. The text is pasted as one block.
- Reeve presses Enter by itself only if the prompt was empty before and then shows the text. The Enter button sends
  along a digest of the prompt or question that the page showed, and Reeve refuses if the screen has another one by now.
- Actions on one pane run one at a time.
- Reeve types into a shell only to start an agent, and only if the shell is at its prompt. In a new window, the shell
  also has to be in the directory of the project, as tmux takes another one if it can't open that.

These checks prevent accidents. They don't limit what someone who has signed in can do.

The last look at a pane and the typing are two steps, a few hundredths of a second apart. What changes between them is
not noticed:

- A dialog that appears right before Enter gets the Enter. This goes for the Enter of Send and for the Enter
  button.
- If the agent ends right before the paste, its shell gets the text, without Enter. In a shell without bracketed paste,
  each complete line of it would run. From tmux 3.7 on, Reeve doesn't paste there.

When Claude Code or Codex change their screens, Reeve can fail to recognise a prompt or a question until it is updated.
It then sends nothing by itself. **Paste anyway** pastes without Enter, and **Enter** works while the screen stands
still. A Codex that waits can show as working.

## Dictation

With `-voice-key`, the page can record a prompt and have a model on [OpenRouter](https://openrouter.ai) transcribe it.
It is **the first and only part of Reeve that contacts a third party**. The dictation of the iOS keyboard gets technical
terms wrong, and a web page can't use the better one of the Claude app. A model that runs on your computer would need a
strong one. So it is an option that is off by default. Without it, the page has no button and the server no route for
recordings.

- **The browser records and the server asks OpenRouter**, so the key never gets to the browser.
- **The text goes into the box, not to the agent.** You read it before you send it.
- **The page makes no other request while it has a recording.** So the box can't change to another conversation, no Send
  overlaps with the text, and an expired sign-in can't replace the page and lose the recording.
- **Hints** are the names in the nearest `.reeve/hints`. The browser sends along which process it showed. If the pane
  has another one by now, Reeve sends no hints, as its directory can be that of another project.
- **Nothing is tried again by itself.** The browser keeps the recording, and you decide.

[What goes to OpenRouter](#what-goes-to-openrouter) is part of the security model.

## Security model

**Whoever can use the page can run commands as you**, as the agents run what they are asked to. The sign-in protects
that. There are no accounts with fewer rights.

### The two modes

`reeve web` starts only with `-local` or `-url`, so a forgotten option never opens the page without sign-in.

|                       | `-local`                           | `-url`                                      |
| --------------------- | ---------------------------------- | ------------------------------------------- |
| Meant for             | browsers on this computer          | browsers anywhere, through a proxy          |
| Sign-in               | none                               | a passkey, always                           |
| Listens on            | loopback addresses only            | loopback by default, or what `-listen` says |
| Answers requests for  | `localhost` and loopback addresses | the host in `-url`                          |
| Requests from a proxy | refused if the proxy marks them    | expected                                    |

In `-local` mode, other users and programs of the computer reach the page. Reeve can't tell a proxy that neither keeps
the host nor adds a header from a local browser, so never put one before this mode.

### Sign-in

- **Only passkeys.** There is no password that could be guessed or entered on a wrong site. The device has to check that
  it is you, for example by your face or its PIN. [go-webauthn](https://github.com/go-webauthn/webauthn) checks the
  answers.
- **Only a shell on the computer can enrol.** `reeve enroll` prints a link that works once, within 10 minutes. Its
  secret is in the part after `#`, which browsers leave out of the address that they request, so it is in no log of
  addresses. The page then sends it in the body of a POST. Reeve stores only its hash.
- **A sign-in lasts 12 hours.** It is kept in memory, so a restart ends it. The cookie has a random token that scripts
  can't read, and it is sent only over HTTPS and never with requests from other sites (`__Host-`, `Secure`, `HttpOnly`,
  `SameSite=Strict`).
- **Each request checks that the passkey still exists.** So `reeve revoke` works at once.
- **Before the sign-in**, Reeve answers only with the pages to sign in, to sign out and to create a passkey, and with
  its static files. They don't say that this is Reeve.

`-url` takes an `https` address. The only exception is `http://localhost`, for tests.

### Requests and pages

These hold in both modes:

- Reeve refuses requests for another host. So a web page elsewhere can't reach it by pointing its own name at your
  computer.
- Every change is a POST, and Reeve refuses those that another site asks for.
- The pages load only Reeve's own files and run no inline scripts (Content Security Policy). No other site can show them
  in a frame, and browsers don't store them. Only the fonts stay in a browser, for a week.
- Replies of agents are Markdown from a source that isn't trusted. HTML in them shows as text, links lead only to web
  and mail addresses, and images are links, as loading one could send data to another site.
- Reeve runs programs such as tmux without a shell, and checks pane IDs against those of tmux. Only the command that
  starts an agent is typed into the shell of a pane. It is set when Reeve starts, never by a request. A request for a
  new agent names a project, which has to be in the list. tmux gets its directory as an argument. The login shell that
  starts a tmux server gets the directory of a session in a variable. Its command has the name of the session, in which
  Reeve keeps only letters with their accents and vowel signs, digits, `-` and `_`.

With `-url`, requests are limited to 1 MB, and recordings to 10 MB. There can be at most 50,000 unfinished sign-ins, of
which the oldest go first. Reeve has no rate limit, so a flood of requests can keep you from signing in while it lasts.
Settings of HTTPS, such as HSTS, are up to the proxy.

### Stored data

All of it is in `~/.local/state/reeve`, or under `XDG_STATE_HOME` if that is set, and only you can read it.

- `passkeys.json` has the public part of each passkey, its name, the public address and the hash of the pending link.
  Nobody can sign in with what it contains, but whoever can change it can add a passkey. So Reeve refuses the file and
  its directory if another user owns them or can write to them. It does not see the access control lists of macOS.
- `statusline/` has the model, the effort, the share of the context and the limits of each Claude Code session, and no
  text.

The browser keeps unsent texts, which sessions are folded, and the theme.

The log has sign-ins, refused attempts, enrolments, and which pane got a text, a key or an agent. It never has the text.
It has no addresses of visitors, as Reeve sees only the proxy.

### What goes to OpenRouter

Only with `-voice-key`, and only when you dictate:

- OpenRouter and the provider of the model (Microsoft or ElevenLabs) get the recording and the hints. What they keep is
  up to them and to the privacy settings of your OpenRouter account.
- The server doesn't store the recording or the text. The browser keeps the text like any other unsent text. The log has
  the pane, the model, the length in bytes and the status, never the recording, the text, the hints or the key.
- The key is in a file, as every user of the computer can see the arguments of a program. Reeve doesn't start if the
  mode of the file lets other users read it. It does not see the access control lists of macOS.
- Reeve reads hints only from a regular file, and follows no symbolic link there. Otherwise a project that you
  downloaded could have another file of yours sent to OpenRouter.
- In `-local` mode, everyone who can open the page can use up the credit of the key. So give the key a spending limit.

### What the sign-in doesn't protect against

- **The account that syncs your passkeys.** Whoever controls it can sign in.
- **The proxy.** It sees everything, and can act as you while you are signed in.
- **Programs that run as you.** They can use tmux directly, and enrol a passkey. This includes the agents, unless they
  run in a sandbox that prevents it.
- **An unlocked device** on which you are signed in, for up to 12 hours.

## Reasons

| Decision                                    | Reason                                                                                              |
| ------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| tmux, not the protocols of the agents       | Both agents work the same way, and you can go on with the same session in the terminal.             |
| A tmux server starts through the login shell | All programs in tmux get the environment of its server, and a service has little in it.             |
| A proxy of your choice, no TLS in Reeve     | Most servers already have a proxy that handles certificates.                                        |
| No second login at a provider in front      | The provider could read all traffic.                                                                |
| No list of users                            | It is a tool for one person. An agent has all rights of its user anyway.                            |
| The browser polls                           | tmux gives a finished screen, so the browser needs no terminal emulator and no open connection.     |
| The terminal title for Codex, not its locks | One process can hold the locks of several conversations. The title has the one that gets the input. |
| No command that installs a service          | A service file is short, and every system needs another one.                                        |
| Sign-ins only in memory                     | Nothing that is stored lets anyone in. The price is a new sign-in after a restart.                  |

## Known limits

- After you go back to an earlier message in Claude Code, the conversation still shows the messages that it dropped.
- Background sessions of Claude Code have no pane, so they are only in the terminal UI.
- Reeve has no notifications, and does not run on Windows.
