package main

import (
	"errors"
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
	// ChangedAt is when the session first reported the two values above, or zero if
	// they were outdated by then.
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
// the one that changed last counts.
func currentWindow(reported []*limitWindow, now time.Time) *limitWindow {
	var current *limitWindow
	for _, window := range reported {
		if window != nil && (current == nil || window.ChangedAt.After(current.ChangedAt)) {
			current = window
		}
	}
	if current == nil || !current.ResetsAt.After(now) {
		return nil
	}
	return current
}

// isOlder tells whether a value is from before another one of the same account:
// it resets earlier, or it is lower, as the used share only grows until the reset.
func (w limitWindow) isOlder(other limitWindow) bool {
	gap := w.ResetsAt.Sub(other.ResetsAt)
	return gap < -sameReset || gap <= sameReset && w.Percent < other.Percent
}

// usage returns what the agent says about the model and the context of a
// session. reported is false for a session of Claude Code without data of its
// status line.
func (s Session) usage() (usage contextUsage, reported bool, err error) {
	var stored claudeUsage
	var storedErr error
	if !s.Codex {
		stored, reported, storedErr = storedClaudeUsage(s.ConfigDir, s.SessionID)
		if stored.Share != nil {
			return stored.contextUsage, true, nil
		}
	}

	switch {
	case s.Transcript == "":
	case s.Codex:
		usage, err = codexUsage(s.Transcript, s.Rollouts)
	default:
		usage, err = claudeTranscriptUsage(s.Transcript)
	}
	if reported {
		// A session that was resumed reports no share before its first answer.
		stored.Tokens = usage.Tokens
		usage = stored.contextUsage
	}
	return usage, reported || s.Codex, errors.Join(storedErr, err)
}

// wholePercent is a share as the agents show it.
func wholePercent(share float64) int {
	return int(math.Round(min(max(share, 0), 100)))
}
