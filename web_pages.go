package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

//go:embed web
var webFiles embed.FS

var webTemplates = template.Must(template.ParseFS(webFiles, "web/templates/*.html"))

// router takes routes, as http.ServeMux does.
type router interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

// noAgents says that there is no program to start an agent with.
const noAgents = "Neither Claude Code nor Codex was found in the PATH of this server."

// sessionsPage is the start page. The browser replaces its Part while it is open.
type sessionsPage struct {
	Part       template.HTML
	CanSignOut bool
}

// routePages routes the requests. Every route names its method, and a change is
// always a POST. Without voice, there is no route for recordings.
func routePages(
	mux router,
	shared *snapshots,
	commands startCommands,
	projects *projectSessions,
	voice *transcriber,
	canSignOut bool,
) {
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		part, _, err := renderPart("sessions", newSessionsPart(shared.current()))
		if err != nil {
			renderError(w, err)
			return
		}
		renderPage(w, http.StatusOK, "sessions.html", sessionsPage{part, canSignOut})
	})
	mux.HandleFunc("GET /updates", func(w http.ResponseWriter, r *http.Request) {
		renderUpdate(w, r, "Sessions", "sessions", newSessionsPart(shared.current()))
	})
	mux.HandleFunc("GET /panes/{id}", func(w http.ResponseWriter, r *http.Request) {
		servePane(w, r, shared.current(), commands, voice != nil)
	})
	mux.HandleFunc("GET /panes/{id}/updates", func(w http.ResponseWriter, r *http.Request) {
		part := newPanePart(shared.current(), r.PathValue("id"), requestedView(r))
		if part.Missing == "" && part.Error != nil && len(part.Messages) == 0 {
			// The browser keeps the part that it shows.
			renderError(w, part.Error)
			return
		}
		renderUpdate(w, r, part.title(), "pane", part)
	})
	newAgents(mux, shared, commands, projects)
	agentActions(mux, shared, commands)
	if voice != nil {
		mux.HandleFunc("POST /panes/{id}/transcribe", voice.serve)
	}
	mux.HandleFunc("GET /static/{name}", serveStatic)
}

func serveStatic(w http.ResponseWriter, r *http.Request) {
	name := "web/static/" + r.PathValue("name")
	// ServeFileFS drops Cache-Control when a file is missing.
	if _, err := fs.Stat(webFiles, name); err != nil {
		http.NotFound(w, r)
		return
	}
	if path.Ext(name) == ".woff2" {
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "max-age=604800") // a week
	}
	http.ServeFileFS(w, r, webFiles, name)
}

// renderPage answers with a whole page.
func renderPage(w http.ResponseWriter, status int, name string, data any) {
	var page bytes.Buffer
	if err := webTemplates.ExecuteTemplate(&page, name, data); err != nil {
		renderError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = page.WriteTo(w)
}

func renderError(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "This page could not be made.", http.StatusInternalServerError)
}

// renderPart makes the part of a page that the browser replaces while the page
// is open. It holds its own digest, which the browser sends along when it asks
// for the next version.
func renderPart(name string, data any) (part template.HTML, digest string, err error) {
	var content bytes.Buffer
	if err := webTemplates.ExecuteTemplate(&content, name, data); err != nil {
		return "", "", err
	}
	digest = fmt.Sprintf("%x", sha256.Sum256(content.Bytes()))
	fmt.Fprintf(&content, `<input type="hidden" id="shown" name="shown" value="%s">`, digest)
	return template.HTML(content.String()), digest, nil //nolint:gosec // the template has escaped it
}

// renderUpdate answers with a part of a page and the page's title, or with 204
// if the browser shows the same part already.
func renderUpdate(w http.ResponseWriter, r *http.Request, title, name string, data any) {
	part, digest, err := renderPart(name, data)
	if err != nil {
		renderError(w, err)
		return
	}
	if r.FormValue("shown") == digest {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, "<title>%s</title>%s", template.HTMLEscapeString(title), part)
}

// messageLength is how many characters of an agent's last message the list has. The
// browser shows as many of them as fit in a line.
const messageLength = 300

// sessionsPart lists the windows of each tmux session with their panes, in
// tmux's order.
type sessionsPart struct {
	Notices []string
	Error   error
	// MayWait is set if the Error can hide that an agent waits.
	MayWait  bool
	Limits   []limitsView
	Sessions []sessionView
}

// sessionView is a tmux session, how many agents it has, and how many of them wait
// or work.
type sessionView struct {
	ID      string
	Name    string
	Agents  int
	Waiting int
	Working int
	Windows []windowView
}

type windowView struct {
	ID     string
	Index  int
	Name   string
	Agents int
	Panes  []paneView
}

// Others is how many panes have no agent.
func (w windowView) Others() int {
	return len(w.Panes) - w.Agents
}

// paneView is a pane, and if it IsAgent the state of its session. Matched is set if
// that is known. Age is that of the last message, or else of what last happened in
// the window.
type paneView struct {
	ID        string
	Index     int
	Address   string
	Label     string
	Directory string

	IsAgent    bool
	Matched    bool
	Status     string
	WaitingFor string
	Title      string
	Message    string
	Age        string
}

func newSessionsPart(s snapshot) sessionsPart {
	now := time.Now()
	part := sessionsPart{Error: s.err, MayWait: s.mayWait, Limits: newLimitsViews(s.limits, now)}
	if notice := s.tmuxNotice(); notice != "" {
		part.Notices = append(part.Notices, notice)
	}
	switch {
	case s.missing["claude"] && s.missing["codex"]:
		part.Notices = append(part.Notices, noAgents)
	case s.missing["claude"] && s.runsClaude():
		part.Notices = append(part.Notices, "Claude Code was not found in the PATH of this server.")
	}

	home, _ := os.UserHomeDir()
	for _, session := range s.tmux {
		view := sessionView{ID: strings.TrimPrefix(session.id, "$"), Name: session.name}
		links := make(map[string]int)
		for _, window := range session.windows {
			// A window can be in several sessions, and several times in one.
			links[window.id]++
			link := ""
			if links[window.id] > 1 {
				link = fmt.Sprintf("-%d", links[window.id])
			}
			shownWindow := windowView{
				ID:    view.ID + "-" + strings.TrimPrefix(window.id, "@") + link,
				Index: window.index,
				Name:  window.name,
			}
			for _, pane := range window.panes {
				shownPane := newPaneView(s, window, pane, now)
				shownPane.ID = view.ID + "-" + paneNumber(pane.id) + link
				shownPane.Directory = shortenHome(pane.directory, home)
				if shownPane.IsAgent {
					shownWindow.Agents++
				}
				switch {
				case link != "":
				case shownPane.Status == "waiting":
					view.Waiting++
				case shownPane.Status == "busy":
					view.Working++
				}
				shownWindow.Panes = append(shownWindow.Panes, shownPane)
			}
			if link == "" {
				view.Agents += shownWindow.Agents
			}
			view.Windows = append(view.Windows, shownWindow)
		}
		part.Sessions = append(part.Sessions, view)
	}
	return part
}

func newPaneView(s snapshot, window tmuxWindow, pane tmuxPane, now time.Time) paneView {
	foreground := s.panes[pane.id].foreground
	view := paneView{
		Index:   pane.index,
		Address: paneAddress(pane.id),
		Label:   paneLabel(pane, foreground),
		IsAgent: foreground.isAgent(),
	}
	if !view.IsAgent {
		return view
	}

	view.Age = formatAge(window.activity, now)
	session, ok := s.shown[pane.id]
	if !ok {
		return view
	}

	view.Matched, view.Title = true, session.Title
	view.Status, view.WaitingFor = session.Status, session.WaitingFor
	if count := len(session.Messages); count > 0 {
		last := session.Messages[count-1]
		view.Message = startOf(last)
		if !last.Time.IsZero() {
			view.Age = formatAge(last.Time, now)
		}
	}
	return view
}

// startOf returns the start of a message in one line, and says if it is the user's.
func startOf(message Message) string {
	text := strings.Join(strings.Fields(message.Text), " ")
	if message.Role == "user" {
		text = "You: " + text
	}
	if characters := []rune(text); len(characters) > messageLength {
		text = string(characters[:messageLength])
	}
	return text
}
