package main

import (
	"strings"
	"testing"
)

const rule = "────────────────────────────────────────"

// promptBox is the end of a Codex screen without a dialog.
const promptBox = rule + `
› Ask Codex to do anything
` + rule + `
  Model low · Context 4% used
  ← for agents · esc to interrupt
`

// TestCodexWaitsFor recognises each dialog of Codex by its text, also as a
// narrow pane wraps it.
func TestCodexWaitsFor(t *testing.T) {
	const permission, input = "permission prompt", "input needed"
	for _, test := range []struct {
		title  string
		want   string
		screen string
	}{
		{"command", permission, `• Running make

  Would you like to run the following command?

  Environment: local

  Reason: Do you want to allow the build?

  $ make


› 1. Yes, proceed (y)
  2. Yes, and don't ask again for commands that start with ` + "`make`" + ` (p)
  3. No, and tell Codex what to do differently (esc)

  Press enter to confirm or esc to cancel

`},
		{"command of a subagent", permission, `  Would you like to run the following command?

  Thread: /root/helper

  $ make

› 1. Yes, proceed (y)
  2. No, and tell Codex what to do differently (esc)

  Press enter to confirm or esc to cancel or o to open thread
`},
		{"edits in a narrow pane", permission, `  Would you like to make the
  following edits?

  Destination:
  /srv/widgets/notes.txt

› 1. Yes, proceed (y)
  2. No, and tell Codex what to
     do differently (esc)

  Press enter to confirm or esc to
  cancel
`},
		{"permissions", permission, `  Would you like to grant these permissions?

  Permission rule: network

› 1. Yes, grant these permissions for this turn (y)
  4. No, continue without permissions (d)

  Press enter to confirm or esc to cancel
`},
		{"network access", permission, `  Do you want to approve network access to "example.com"?

› 1. Yes, just this once (y)
  2. No, and tell Codex what to do differently (esc)

  Press enter to confirm or esc to cancel
`},
		{"tool of an MCP server", permission, `  Field 1/1 (1 required unanswered)
  Allow the stock MCP server to run tool "order_parts"?

  part: bolt

  › 1. Allow   Run the tool and continue
    2. Cancel  Cancel this tool call
  enter to submit | esc to cancel
`},
		{"form of an MCP server", input, `  Field 1/2 (1 required unanswered)
  Server: stock

  Which size of box do you need?

  name
  ` + rule + `
  › Type your answer (optional)
  ` + rule + `
  enter to submit answer | ^p / ^n change field | f6 to decline | esc to cancel
`},
		{"blocking question", input, `  Question 1/1 (1 unanswered)
  Which size should the widget have?

  › 1. Small              Use a compact widget.
    2. None of the above  Optionally, add details in notes (tab)

  tab to add notes | enter to submit answer | esc to interrupt
`},
		{"last blocking question in a narrow pane", input, `  Question 2/2 (1 unanswered)
  Which colour should the widget
  have?

  › 1. Red   Use red.
    2. Blue  Use blue.

  tab to add notes
  enter to submit all
  ←/→ to navigate questions
  esc to interrupt
`},
		{"notes for a blocking question", input, `  Question 1/2 (2 unanswered)
  Which size should the widget have?

  › 3. None of the above  Optionally, add details in notes (tab)
  ` + rule + `
  › Add notes
  ` + rule + `
  tab or esc to clear notes | enter to submit answer | ←/→ to navigate questions
`},
		{"unanswered blocking questions", input, `  Submit with unanswered questions?
  1 unanswered question

  › 1. Proceed  Submit with 1 unanswered question
    2. Go back  Return to the first unanswered question

  Press enter to confirm or esc to go back
`},
		{"asynchronous question", input, `• Working (4s • esc to interrupt)

• Queued follow-up inputs

  1 of 2
  Which size should the widget be?

  › 1. Small
    2. Other

  enter submit   ^] skip   shift+→ main prompt   shift+← next question
`},
		{"asynchronous question without choices in a narrow pane", input, `• Queued follow-up inputs

  What name should the widget get?

  Type your answer

  enter submit   ^] skip
  shift+→ main prompt
`},
		{"collapsed question", input, `• Working (23s • esc to interrupt)

• Queued follow-up inputs
  ? 1 question · 8s
    shift+← to answer
` + promptBox},
		{"collapsed questions with a blank line in between", input, `• Queued follow-up inputs
  ? 2 questions
    shift+← to answer
          
` + promptBox},
		{"collapsed question below a queued message", input, `• Queued follow-up inputs
  ↳ and then test it
  ? 1 question
    shift+← to answer
` + promptBox},

		{"prompt", "", promptBox},
		{"empty screen", "", "\n\n"},
		{"queued message", "", `• Queued follow-up inputs
  ↳ and then test it
    shift+← edit last queued message
` + promptBox},
		{"asynchronous question that has passed", "", `? Which size should the widget be?

  • Small
  • Large

  Worked for 5s • 7:34 PM

` + promptBox},
		{"menu that the user opened", "", `• Codex can ask: Submit with unanswered questions?
  Choose Proceed to submit, or Go back to return.

  Select Reasoning Level

› 1. Low (current)  Fast responses with lighter reasoning
  2. High           Greater reasoning depth

  Press enter to confirm or esc to go back
`},
		{"quoted dialogs", "", `• Codex can show these:

  Would you like to run the following command?
  Press enter to confirm or esc to cancel

  Question 1/1 (1 unanswered)
  tab to add notes | enter to submit answer | esc to interrupt

  Submit with unanswered questions?
  Press enter to confirm or esc to go back

  ? 1 question
    shift+← to answer

  Worked for 5s • 7:34 PM

` + promptBox},
	} {
		if got := codexWaitsFor(test.screen); got != test.want {
			t.Errorf("%s: waits for %q, want %q", test.title, got, test.want)
		}
		// Codex can fill its lines up with spaces.
		padded := strings.ReplaceAll(test.screen, "\n", "    \n")
		if got := codexWaitsFor(padded); got != test.want {
			t.Errorf("%s with padded lines: waits for %q, want %q", test.title, got, test.want)
		}
	}
}
