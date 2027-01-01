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
	// ShowsScreen makes the page show the screen of the agent.
	ShowsScreen bool
	// PastesAnyway offers to paste the text where no prompt is recognised, and
	// Enters to press Enter there.
	PastesAnyway bool
	Enters       bool
	// Started makes the page follow an agent that was started, and Closed drops
	// the texts that the browser has for one that was closed.
	Started bool
	Closed  bool
}

// agentActions routes the actions on agents and idle shells. One runs at a time in
// each pane, so that two never mix.
func agentActions(mux *http.ServeMux, shared *snapshots, commands startCommands) {
	var running sync.Map
	route := func(name string, act func(shownAgent, *http.Request) actionAnswer) {
		mux.HandleFunc("POST /panes/{id}/"+name, func(w http.ResponseWriter, r *http.Request) {
			process, err := strconv.Atoi(r.FormValue("process"))
			if err != nil {
				http.Error(w, "The process of the agent is missing.", http.StatusBadRequest)
				return
			}
			agent := shownAgent{pane: "%" + r.PathValue("id"), process: process}
			lock, _ := running.LoadOrStore(agent.pane, &sync.Mutex{})
			lock.(*sync.Mutex).Lock()
			defer lock.(*sync.Mutex).Unlock()

			if conversation := r.FormValue("conversation"); conversation != "" {
				agent.session = shared.current().shown[agent.pane]
				if agent.session.SessionID != conversation {
					_, err := shownAgent{pane: agent.pane, process: process}.check()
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
		send := agent.sendPrompt
		if r.FormValue("anyway") != "" {
			send = agent.pasteAnyway
		}
		arrived, err := send(r.FormValue("text"))
		// The conversation says enough about these.
		plain := slices.Contains([]error{nil, emptyPrompt, otherAgent, otherConversation, synchronizedPane}, err)
		answer := actionAnswer{
			Note:        actionNote(err),
			Arrived:     arrived,
			ShowsScreen: !plain,
			Enters:      errors.Is(err, pastedAnyway),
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
		err := agent.pressEnter(digest)
		// The button stays for another try where no prompt is recognised.
		isOver := slices.Contains([]error{nil, otherAgent, otherConversation, agentWaits}, err)
		return actionAnswer{
			Note:        actionNote(err),
			ShowsScreen: true,
			Enters:      !isOver && strings.HasPrefix(digest, screenDigest),
		}
	})
	route("stop", func(agent shownAgent, _ *http.Request) actionAnswer {
		err := agent.stop()
		return actionAnswer{Note: actionNote(err), ShowsScreen: err == nil}
	})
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
