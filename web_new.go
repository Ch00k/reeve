package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
)

const (
	unknownProject refusal = "Nothing was started: this project is not in the list any more. Reload the page."
	// startFailed is for an error that only the log has.
	startFailed = "Something went wrong. The log of Reeve has the reason."
)

// newAgentPage lists the projects in which an agent can start in a new window.
type newAgentPage struct {
	Notice      string
	Directories []projectsView
	Starts      []startButton
}

// projectsView is a projects directory with its projects, by the name of its session.
type projectsView struct {
	Session   string
	Directory string
	Projects  []string
	Error     error
}

// startAnswer says why an agent does not show, and leads to its pane if there is one.
type startAnswer struct {
	Note    string
	Address string
}

// newAgents routes the page that starts agents in new windows.
func newAgents(mux router, shared *snapshots, commands startCommands, projects *projectSessions) {
	mux.HandleFunc("GET /new", func(w http.ResponseWriter, _ *http.Request) {
		renderPage(w, http.StatusOK, "new.html", newNewAgentPage(commands, projects))
	})
	mux.HandleFunc("POST /new", func(w http.ResponseWriter, r *http.Request) {
		agent := r.FormValue("agent")
		size, err := requestedSize(r)
		if err != nil || !slices.Contains(agentPrograms, agent) {
			http.Error(w, "The agent or the size of the screen is missing.", http.StatusBadRequest)
			return
		}

		var pane string
		session, err := projects.findProject(r.FormValue("session"), r.FormValue("project"))
		if err == nil {
			pane, err = projects.startAgent(session, r.FormValue("project"), agent, commands.of(agent), size)
			shared.drop()
		}
		if err == nil {
			w.Header().Set("HX-Redirect", paneAddress(pane))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		answer := startAnswer{Note: startFailed}
		if errors.As(err, new(refusal)) {
			answer.Note = actionNote(err)
		} else {
			log.Print(err)
		}
		if pane != "" && !errors.Is(err, windowLost) {
			answer.Address = paneAddress(pane)
		}
		renderPage(w, http.StatusOK, "start-answer", answer)
	})
}

func newNewAgentPage(commands startCommands, projects *projectSessions) newAgentPage {
	page := newAgentPage{Starts: startButtons(commands, missingPrograms())}
	if len(page.Starts) == 0 {
		page.Notice = noAgents
	}

	home, _ := os.UserHomeDir()
	for _, session := range projects.configured() {
		names, err := session.projects()
		page.Directories = append(page.Directories, projectsView{
			Session:   session.name,
			Directory: shortenHome(session.directory, home),
			Projects:  names,
			Error:     err,
		})
	}
	return page
}

// requestedSize returns the size of the screen that fits in the browser.
func requestedSize(r *http.Request) (screenSize, error) {
	columns, columnsErr := strconv.Atoi(r.FormValue("columns"))
	rows, rowsErr := strconv.Atoi(r.FormValue("rows"))
	return screenSize{columns, rows}.limited(), errors.Join(columnsErr, rowsErr)
}
