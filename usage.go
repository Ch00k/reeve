package main

import (
	"math"
	"time"
)

// contextUsage is the model of a conversation and how full its context is, as
// far as the agent says it.
type contextUsage struct {
	Model  string
	Effort string
	// Share is the used part of the context in percent, or nil if it is unknown.
	Share *float64
	// Tokens is the used part of the context if only that is known.
	Tokens int
}

// limitWindow is how much of a limit is used in a span of time.
type limitWindow struct {
	Percent  float64
	ResetsAt time.Time
}

// usageLimits has the windows of an account. One that it doesn't have, or whose
// value is unknown, is nil.
type usageLimits struct {
	FiveHours *limitWindow
	Week      *limitWindow
}

// usageAge is after how long all windows of a report have reset.
const usageAge = 8 * 24 * time.Hour

// usage returns what the transcript of a session says about its model and
// context.
func (s Session) usage() (contextUsage, error) {
	switch {
	case s.Transcript == "":
		return contextUsage{}, nil
	case s.Codex:
		return codexUsage(s.Transcript, s.Rollouts)
	default:
		return claudeTranscriptUsage(s.Transcript)
	}
}

// wholePercent is a share as the agents show it.
func wholePercent(share float64) int {
	return int(math.Round(min(max(share, 0), 100)))
}
