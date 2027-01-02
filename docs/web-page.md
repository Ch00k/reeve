# The web page

`reeve web` serves a page with your tmux sessions, and with the Claude Code and Codex agents that run in them.
[Set up Reeve](setup.md) says how to start it, on your computer only or also for your phone.

- [The list of sessions](#the-list-of-sessions)
- [The page of a pane](#the-page-of-a-pane)
- [Send prompts and stop agents](#send-prompts-and-stop-agents)
- [Answer questions](#answer-questions)
- [Dictate](#dictate)
- [New agents](#new-agents)
- [Start and close agents](#start-and-close-agents)
- [When Reeve refuses](#when-reeve-refuses)

## The list of sessions

The page lists the tmux sessions and their windows, in tmux's order. Under each window you see the panes that run Claude
Code or Codex, with their state, title, the start of the last message and its age. Without a message, the age is the
time since anything last happened in the window. On top, the page shows how much of the 5-hour and the weekly limit of
each agent is used.

- Select a tmux session to fold it. It still shows how many agents it has, and how many of them wait or work. Without an
  agent, it shows its number of windows. Your browser remembers which sessions are folded.
- Select a window to see its panes without an agent, with their command and directory.
- Type in the filter to see only the windows with that text in their name or in the title of an agent.
- If an agent waits for you, a button shows how many do. Select it to see only those agents.
- **New agent** leads to your projects, where you [start an agent](#new-agents).
- The half-filled circle opens the themes: Flat, Light and Dark. Your browser remembers the theme.

The list is updated every 3 seconds while it is visible and no text in it is selected.

## The page of a pane

Open a pane to read the last 30 messages of its agent's conversation, or switch to the agent's screen. The screen is
what the pane shows now, without tmux's history. It shows by itself while the agent waits for your answer, and if Reeve
doesn't know which conversation the pane shows. For Codex, Reeve needs the conversation's ID in the
[terminal title](setup.md#terminal-title-of-codex).

Replies are rendered as Markdown. Images in them are links, and links to anything but web and mail addresses are plain
text. The page is updated every second while it is visible and no text on it is selected. Tabs lead to the other panes
of the window. Without an agent, a pane shows only its directory and whether its shell is idle or which program runs.

Above a conversation you see its model, its effort and how much of its context is used, as the agent itself calculates
it. Shares from 80% on are highlighted. For Claude Code, the limits and the share of the context need its
[status line](setup.md#status-line-of-claude-code):

- Without it, the page shows the model, the effort and the tokens in the context from the transcript, and no limits of
  Claude Code.
- A limit shows no value after its reset until a session reports a new one.

## Send prompts and stop agents

Below the conversation or the screen, you can write a prompt to the agent:

- **Send** puts your text into the agent's prompt in tmux and presses Enter. An agent that is still working gets it as
  in the terminal: it queues the message or takes it into its work. If the prompt already had a text, such as one you
  started in the terminal, Send adds yours on a new line, and Enter sends both.
- **Stop** is there while the agent works, next to what it does. It presses Escape, which stops the agent's work. The
  page then shows the screen.
- **Cancel** is there on the screen if Stop is not, while the agent asks something, lists completions or shows no
  prompt. It presses Escape too, which closes the question, the list or the dialog.
- **Up**, **Down** and **Enter** are there on the screen. They press these keys, for example to
  [answer a question](#answer-questions).
- **Paste anyway** appears if Send didn't recognise the prompt on the screen, for example while a subagent of Claude
  Code is open. It puts your text where the cursor is. Check the screen, then press Enter. It needs tmux 3.7 or later.

Next to Stop, the page shows which file Claude Code reads or edits, or how it describes the command or the subagent that
it runs. Of a command without a description, it shows the first line. This can be a few seconds late. In all other
cases, and for Codex, the page says "Working". If Reeve can't tell whether the agent works, it says "May be working".

Send presses Enter by itself only if the prompt was empty and shows your text within half a second. Otherwise the page
shows the screen and tells you what to do.

Your browser keeps an unsent prompt for each conversation, also after you close the page. Reeve logs which pane got a
text or a key, never the text.

## Answer questions

While an agent waits for an answer, the prompt box is hidden. Answer on the screen with **Up**, **Down** and **Enter**,
as in the terminal, or close the question with **Cancel**. These buttons come in addition:

- **Answer**, below the conversation, leads to the screen.
- **Insert** takes the place of Send when you select the row for an answer of your own: `Type something else` in Claude
  Code, and `Other` or `None of the above` in Codex. A question of Codex without choices has it right away. Insert puts
  your text into the question. Check it, then press Enter.
- **Open the question** appears if Codex shows its question only as a line above the prompt.

Read the question before you press Enter. One that is longer than the pane is cut off on the page too, so you may see
only the end of a long command.

If Reeve doesn't recognise the row for your own answer, for example in a very narrow pane, there is no box. Cancel then
closes the question, and you can send your answer as a prompt. A question of Codex can need a second Cancel, as the
first one only clears open notes or collapses the question.

An answer that you have not inserted stays with its question, and moves to the prompt box once the agent no longer
waits.

## Dictate

The button with the microphone is there if you [turned dictation on](setup.md#dictate-prompts) and your browser can
record. It also works for an answer of your own to a question.

1. Select the microphone and speak. The browser asks for your permission the first time.
2. Select the button again. Your text appears at the cursor in the box a few seconds later.
3. Check the text, then send it yourself. Dictation never sends anything to the agent.

**Cancel** drops the recording, also while it is being transcribed.

From the start of a recording until its text is in the box, the page stands still: it isn't updated, and the buttons for
the agent are off. To stop the agent meanwhile, cancel the recording first.

- **After 5 minutes**, the recording ends by itself, with a countdown for the last 30 seconds. All of it is transcribed.
  Record again to add more.
- **If the page is hidden or the microphone is taken away**, for example by a call or a locked screen, the recording
  ends too. What was recorded until then is transcribed once you are back on the page.
- **After an error**, the page keeps the recording. **Try again** sends it again, and **Discard** drops it.
- **If your sign-in has expired**, sign in again in another tab, then select **Try again**. On an iPhone, a page that
  you opened from the home screen has no other tab, so there the recording is lost.

Reeve asks before you follow a link away from a recording. When you go back, reload or close the page, the browser can
skip the question, as on iOS. The recording is only in the memory of the page, so it is lost then, or when iOS ends it.

## New agents

**New agent**, above the list of sessions, opens a page with your projects. These are the subdirectories of the
directories that you [named with `-projects`](setup.md#name-your-projects-directories), also those behind links, but not
the hidden ones. In each directory, the ones that changed last come first: those with a new file or directory in them,
or with a commit. Type in the filter to find one by its name.

**Start Claude** and **Start Codex** open a new tmux window in the directory of that project and start the agent there.
Then its page opens. The window has the name of the project, and is in the session of its projects directory, such as
`reeve-personal`. It starts at the size of your browser, and takes the size of a terminal once you open it there.

- Reeve types the agent's command into the shell of the window. So aliases work, and so do tools that load a directory's
  environment at the prompt. [These are the commands](#start-and-close-agents).
- If a startup file of your shell asks a question, for example with `read -n`, it can get the command as the answer.
- If you ended the session meanwhile, Reeve makes it again.
- If the shell isn't at its prompt within 10 seconds, or no agent shows within 5 seconds after that, the window stays.
  The page says so and leads to it.
- The agent can first ask whether you trust the directory. Answer it on its screen.

### New projects

Make the directory of a new project in one of your projects directories yourself, for example with `git clone`. Then
reload the page. The project is the first one of that directory.

## Start and close agents

If the shell of a pane is idle, **Start Claude** and **Start Codex** start an agent in it. Reeve presses Ctrl-C to clear
a half-typed line, waits for the prompt, clears the screen, then types the command and presses Enter. What was on the
screen stays in tmux's history. Reeve types nothing if the shell is busy or in another directory than your page showed.
Only shells that edit their command line count, such as bash, zsh and fish.

- A shell that waits in `read -e` or `read -n`, or in fish in any `read`, looks idle too. It loses that input.
- If Ctrl-C doesn't interrupt in your shell (`stty intr`), a half-typed line stays, and the agent's command is added to
  it.
- The agent can first ask whether you trust the directory. Answer it on its screen.

These are the default commands:

```
claude
codex --no-daemon -c 'tui.terminal_title=["activity","thread-name","project-name","thread-id"]'
```

`-claude` and `-codex` of `reeve web` set others, which can be aliases of your shell:

```
reeve web -local -claude 'claude --model opus'
```

If an agent's program is not in the `PATH` of Reeve, its button is missing unless you set its command.

**Close** asks first, then ends the agent with SIGTERM. The shell is back, and you can resume the conversation later. An
agent started without a shell can take its pane with it. Closing Codex can also stop other conversations in it, such as
one that you left with `/new`. If its daemon keeps the conversation, Codex may go on working in the background, and the
page says so. The browser drops the unsent text of a closed agent.

## When Reeve refuses

Reeve checks where your text or Enter would go, and refuses if that is something else than the page showed. It says why
on the page. **Up**, **Down**, **Stop** and **Cancel** act on what the agent shows by then, even if that has changed
since you looked. Reeve refuses them only if it sees that the pane has another agent or another conversation by now, or
passes its input on to others (`synchronize-panes`).

**Send** puts nothing into the pane in these cases:

- The screen shows something else than the prompt of the conversation, such as a dialog, a list or a subagent. Subagents
  of Codex take no messages at all.
- The agent's prompt already has a text, and the cursor is not at its end.
- The pane has another agent or another conversation than your page showed. If Reeve doesn't know the conversation, it
  sends the text to the one on the screen.
- The pane passes its input on to others (`synchronize-panes`).

**Insert** puts nothing into the pane if another question or another row is selected by now.

**Enter** acts only on what the page shows:

- If the prompt or the question is another one by now, or another answer is selected, Reeve doesn't press Enter, and the
  page shows the new screen. Where Reeve recognises neither a prompt nor a question, any change on the screen counts, so
  Enter usually works only once the agent has stopped. This also holds when Codex asks to edit files, as it shows the
  edits above the question.
- For half a second after the question, the selected answer or the text in the prompt has changed on the page, Enter
  does nothing, so that a double tap can't answer the next question too.
- If the screen doesn't change after a key, Reeve refuses Enter for up to 10 seconds, as the agent may still be about to
  act on that key. Where it recognises neither a prompt nor a question, it always refuses a second Enter for 2 seconds.

In one case Enter can still go wrong: if a dialog appears in the few hundredths of a second between Reeve's last look
and Enter, Enter confirms the answer that the dialog has preselected.
