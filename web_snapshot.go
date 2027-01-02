package main

import (
	"errors"
	"os/exec"
	"slices"
	"sync"
	"time"
)

// snapshotAge is how long the pages use a snapshot before they need another. It is
// shorter than the 3 seconds between two updates of the list, as it counts from the
// end of the reading.
const snapshotAge = 2 * time.Second

// snapshot is what the pages show of tmux and the agents, all read at once.
type snapshot struct {
	tmux []tmuxSession
	// tmuxFailed is set when tmux could not list its sessions.
	tmuxFailed bool
	// panes has the panes in which a program runs, by their id, and shown the
	// session of the agent in the foreground of a pane, if it is known.
	panes    map[string]terminalPane
	shown    map[string]Session
	sessions []Session
	limits   []accountLimits
	// mayWait is set if an error can hide that an agent waits.
	mayWait bool
	err     error
	// missing has the programs that are not installed: tmux, claude or codex.
	missing map[string]bool
	readAt  time.Time
}

// tmuxNotice says why there are no panes, or "" if there are some or tmux
// failed.
func (s snapshot) tmuxNotice() string {
	switch {
	case s.missing["tmux"]:
		return "tmux was not found in the PATH of this server."
	case len(s.tmux) == 0 && !s.tmuxFailed:
		return "No tmux session is running."
	}
	return ""
}

// findPane finds a pane by its id, with the session and window it is in.
func (s snapshot) findPane(id string) (session tmuxSession, window tmuxWindow, pane tmuxPane, found bool) {
	for _, session := range s.tmux {
		for _, window := range session.windows {
			for _, pane := range window.panes {
				if pane.id == id {
					return session, window, pane, true
				}
			}
		}
	}
	return
}

// runsClaude reports whether Claude Code is in the foreground of a pane.
func (s snapshot) runsClaude() bool {
	for _, pane := range s.panes {
		if pane.foreground.name == "claude" {
			return true
		}
	}
	return false
}

// readSnapshot reads the current state. The sessions of an agent whose list
// fails are the previous ones.
func readSnapshot(previous []Session) snapshot {
	listed := loadSessions(1)
	listed.sessions = listed.withLastKnown(previous)
	limits, limitsErr := readLimits(listed, time.Now())
	s := snapshot{
		tmux:       listed.tmux,
		tmuxFailed: listed.tmuxFailed,
		panes:      make(map[string]terminalPane),
		shown:      make(map[string]Session),
		sessions:   listed.sessions,
		limits:     limits,
		mayWait:    listed.err != nil,
		err:        errors.Join(listed.err, limitsErr),
		missing:    missingPrograms(),
	}

	for _, pane := range listed.panes {
		s.panes[pane.id] = pane
		if i := slices.IndexFunc(s.sessions, pane.shows); i >= 0 {
			s.shown[pane.id] = s.sessions[i]
		}
	}

	s.readAt = time.Now()
	return s
}

// missingPrograms returns which of tmux, claude and codex are not installed.
func missingPrograms() map[string]bool {
	missing := make(map[string]bool)
	for _, program := range []string{"tmux", "claude", "codex"} {
		_, err := exec.LookPath(program)
		missing[program] = errors.Is(err, exec.ErrNotFound)
	}
	return missing
}

// snapshots gives all requests the same snapshot, read when one of them needs
// it. Its age counts from the end of the reading, so requests that waited for
// a slow one use its result.
type snapshots struct {
	mu   sync.Mutex
	last snapshot
}

func (s *snapshots) current() snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	if time.Since(s.last.readAt) > snapshotAge {
		s.last = readSnapshot(s.last.sessions)
	}
	return s.last
}

// drop makes the next request read the state again, as after a change by Reeve itself.
func (s *snapshots) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.last.readAt = time.Time{}
}
