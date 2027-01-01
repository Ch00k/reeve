package main

import (
	"math"
	"time"
)

// contextUsage is the model of a conversation and how full its context is, as
// far as the agent says it.
type contextUsage struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Share is the used part of the context in percent, or nil if it is unknown.
	Share *float64 `json:"context_percent,omitempty"`
	// Tokens is the used part of the context if only that is known.
	Tokens int `json:"-"`
}

// limitWindow is how much of a limit is used in a span of time.
type limitWindow struct {
	Percent  float64   `json:"used_percent"`
	ResetsAt time.Time `json:"resets_at"`
	// ChangedAt is when an agent first reported the two values above.
	ChangedAt time.Time `json:"changed_at"`
}

// usageLimits has the windows of an account. One that it doesn't have, or whose
// value is unknown, is nil.
type usageLimits struct {
	FiveHours *limitWindow `json:"five_hours,omitempty"`
	Week      *limitWindow `json:"week,omitempty"`
}

// usageAge is after how long all windows of a report have reset.
const usageAge = 8 * 24 * time.Hour

// sameReset is how far two reset times of the same window can be apart.
const sameReset = time.Hour

// currentWindow returns the value that counts out of those that sessions report
// for a window, or nil after its reset. An idle session repeats an old value, so
// the one with a later reset counts, or else the one that changed last.
func currentWindow(reported []*limitWindow, now time.Time) *limitWindow {
	var current *limitWindow
	for _, window := range reported {
		if window == nil || !window.ResetsAt.After(now) {
			continue
		}
		if current == nil || window.replaces(*current) {
			current = window
		}
	}
	return current
}

func (w limitWindow) replaces(other limitWindow) bool {
	if gap := w.ResetsAt.Sub(other.ResetsAt); gap.Abs() > sameReset {
		return gap > 0
	}
	return w.ChangedAt.After(other.ChangedAt)
}

// usage returns what the agent says about the model and the context of a
// session. reported is false for a session of Claude Code without data of its
// status line.
func (s Session) usage() (usage contextUsage, reported bool, err error) {
	if !s.Codex {
		stored, found, err := storedClaudeUsage(s.ConfigDir, s.SessionID)
		if found || err != nil {
			return stored.contextUsage, found, err
		}
	}

	switch {
	case s.Transcript == "":
	case s.Codex:
		usage, err = codexUsage(s.Transcript, s.Rollouts)
	default:
		usage, err = claudeTranscriptUsage(s.Transcript)
	}
	return usage, s.Codex, err
}

// wholePercent is a share as the agents show it.
func wholePercent(share float64) int {
	return int(math.Round(min(max(share, 0), 100)))
}
