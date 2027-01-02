package main

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// actionAnswer says on a pane's page how an action on its agent went.
type actionAnswer struct {
	Note string
	// Arrived is set once the browser no longer has to keep the text that it sent.
	Arrived bool
	// Sent is set once Enter was pressed in the prompt, which the agent then works on.
	Sent bool
	// ShowsScreen makes the page show the screen of the agent.
	ShowsScreen bool
	// PastesAnyway offers to paste the text where no prompt is recognised.
	PastesAnyway bool
	// Started makes the page follow an agent that was started, and Closed drops
	// the texts that the browser has for one that was closed.
	Started bool
	Closed  bool
}

// paneActions is what the actions on a pane share.
type paneActions struct {
	running sync.Mutex
	pending pendingKey
}

// agentActions routes the actions on agents and idle shells. One runs at a time in
// each pane, so that two never mix.
func agentActions(mux router, shared *snapshots, commands startCommands) {
	var panes sync.Map
	route := func(name string, act func(shownAgent, *http.Request) actionAnswer) {
		mux.HandleFunc("POST /panes/{id}/"+name, func(w http.ResponseWriter, r *http.Request) {
			process, err := strconv.Atoi(r.FormValue("process"))
			if err != nil {
				http.Error(w, "The process of the agent is missing.", http.StatusBadRequest)
				return
			}
			agent := shownAgent{pane: "%" + r.PathValue("id"), process: process}
			value, _ := panes.LoadOrStore(agent.pane, &paneActions{})
			actions := value.(*paneActions)
			actions.running.Lock()
			defer actions.running.Unlock()
			agent.pending = &actions.pending

			if conversation := r.FormValue("conversation"); conversation != "" {
				agent.session = shared.current().shown[agent.pane]
				if agent.session.SessionID != conversation {
					_, err := shownAgent{pane: agent.pane, process: process}.checkShown()
					if err == nil {
						err = otherConversation
					}
					renderPage(w, http.StatusOK, "answer", actionAnswer{Note: actionNote(err)})
					return
				}
			}
			if r.Context().Err() != nil {
				// The browser keeps the text, so it can come again.
				http.Error(w, "The browser no longer waits for this.", http.StatusServiceUnavailable)
				return
			}
			renderPage(w, http.StatusOK, "answer", act(agent, r))
		})
	}

	route("prompt", func(agent shownAgent, r *http.Request) actionAnswer {
		send, inserts := agent.sendPrompt, r.FormValue("insert") != ""
		switch {
		case r.FormValue("anyway") != "":
			send = agent.pasteAnyway
		case inserts:
			send = func(text string) (bool, error) { return agent.insertAnswer(text, r.FormValue("digest")) }
		}
		arrived, err := send(r.FormValue("text"))
		// The conversation says enough about these, but an answer shows only on the screen.
		plain := slices.Contains([]error{nil, emptyPrompt, otherAgent, otherConversation, synchronizedPane}, err)
		answer := actionAnswer{
			Note:        actionNote(err),
			Arrived:     arrived,
			Sent:        err == nil && !inserts,
			ShowsScreen: !plain || inserts,
		}
		if errors.Is(err, noPrompt) {
			canPaste, err := canPasteBracketed(agent.pane)
			if err != nil {
				log.Print(err)
			}
			if answer.PastesAnyway = canPaste; canPaste {
				answer.Note = actionNote(noKnownPrompt)
			}
		}
		return answer
	})
	route("enter", func(agent shownAgent, r *http.Request) actionAnswer {
		digest := r.FormValue("digest")
		err := agent.pressEnter(digest, r.FormValue("waits") != "")
		return actionAnswer{
			Note:        actionNote(err),
			Sent:        err == nil && strings.HasPrefix(digest, string(promptTarget)),
			ShowsScreen: true,
		}
	})
	for name, key := range map[string]string{"up": "Up", "down": "Down", "stop": "Escape", "open": openQuestionKey} {
		route(name, func(agent shownAgent, _ *http.Request) actionAnswer {
			err := agent.pressOther(key)
			return actionAnswer{Note: actionNote(err), ShowsScreen: err == nil}
		})
	}
	route("close", func(agent shownAgent, _ *http.Request) actionAnswer {
		closed, err := agent.close()
		return actionAnswer{Note: actionNote(err), Closed: closed, ShowsScreen: errors.Is(err, stillRuns)}
	})
	for _, program := range agentPrograms {
		route("start/"+program, func(pane shownAgent, r *http.Request) actionAnswer {
			shell := shownShell{pane: pane.pane, process: pane.process, directory: r.FormValue("directory")}
			err := shell.start(program, commands.of(program))
			return actionAnswer{Note: actionNote(err), Started: err == nil || errors.Is(err, notStarted)}
		})
	}
}

// actionNote returns what to tell the user about the error of an action.
func actionNote(err error) string {
	var refused refusal
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refused):
		return refused.Error()
	}
	log.Print(err)
	return "Something went wrong. Check the screen before you try again."
}
