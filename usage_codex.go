package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// codexBaseTokens are in the context of every conversation. Codex leaves them
// out of the share that it shows.
const codexBaseTokens = 12000

// codexTokens is what a token_count says about the context.
type codexTokens struct {
	Last struct {
		Total int `json:"total_tokens"`
	} `json:"last_token_usage"`
	Window int `json:"model_context_window"`
}

// share is the used part of the context in percent, calculated and rounded as
// Codex does it, or nil if it doesn't know the size of the context.
func (t codexTokens) share() *float64 {
	if t.Window <= codexBaseTokens {
		return nil
	}
	size := float64(t.Window - codexBaseTokens)
	used := float64(max(0, t.Last.Total-codexBaseTokens))
	left := math.Round(max(0, size-used) / size * 100)
	share := 100 - left
	return &share
}

// codexLimits is what a token_count says about one of the account's limits. Some
// models have a limit of their own, with another ID.
type codexLimits struct {
	ID        string       `json:"limit_id"`
	Primary   *codexWindow `json:"primary"`
	Secondary *codexWindow `json:"secondary"`
}

type codexWindow struct {
	Percent  float64 `json:"used_percent"`
	Minutes  int     `json:"window_minutes"`
	ResetsAt int64   `json:"resets_at"` // Unix seconds
}

// codexUsage reads the model, the effort and the context of a conversation from
// its newest file, or else from those before it.
func codexUsage(path string, files map[string]string) (contextUsage, error) {
	var usage contextUsage
	var counted bool
	end := int64(wholeFile)
	// Counting the files ends the loop also if they name each other in a circle.
	for range len(files) + 1 {
		err := scanTranscriptTail(path, end, func(line []byte) bool {
			event, ok := codexUsageEvent(line)
			if !ok {
				return false
			}

			payload := event.Payload
			switch {
			case payload.Type == "token_count":
				if !counted && payload.Info != nil {
					usage.Share, counted = payload.Info.share(), true
				}
			case usage.Model != "":
			case event.Type == "turn_context":
				usage.Model, usage.Effort = payload.Model, payload.Effort
			default:
				usage.Model, usage.Effort = payload.Settings.Model, payload.Settings.Effort
			}
			return usage.Model != "" && counted
		})
		if err != nil {
			return usage, err
		}
		if usage.Model != "" && counted {
			break
		}

		meta, err := readCodexMeta(path)
		if err != nil {
			return usage, err
		}
		earlier, ok := files[meta.HistoryBase.FileID]
		if !ok {
			break
		}
		path, end = earlier, meta.HistoryBase.End
	}
	return usage, nil
}

// codexUsageEvent parses the lines of a transcript that say something about the
// model, the context or the limits.
func codexUsageEvent(line []byte) (codexEvent, bool) {
	var event codexEvent
	relevant := slices.ContainsFunc(
		[]string{`"token_count"`, `"turn_context"`, `"thread_settings_applied"`},
		func(name string) bool { return bytes.Contains(line, []byte(name)) },
	)
	if !relevant || json.Unmarshal(line, &event) != nil {
		return codexEvent{}, false
	}
	switch event.Payload.Type {
	case "token_count", "thread_settings_applied":
		return event, event.Type == "event_msg"
	}
	return event, event.Type == "turn_context"
}

// The limits are searched for in the last codexLimitBytes of codexLimitFiles
// transcripts. For an account without limits, all transcripts would otherwise be
// read completely.
const (
	codexLimitFiles = 20
	codexLimitBytes = 1024 * 1024
)

// codexAccountLimits returns the limits in the newest token_count that has them,
// out of the transcripts in Codex's directory that were written last.
func codexAccountLimits(dir string, now time.Time) (usageLimits, error) {
	paths, errs := codexRollouts(filepath.Join(dir, "sessions"))
	archived, err := rolloutsBelow(filepath.Join(dir, "archived_sessions"))
	paths, errs = append(paths, archived...), errors.Join(errs, err)

	type rollout struct {
		path    string
		written time.Time
	}
	var rollouts []rollout
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = errors.Join(errs, err)
			}
			continue
		}
		rollouts = append(rollouts, rollout{path, info.ModTime()})
	}
	slices.SortFunc(rollouts, func(a, b rollout) int { return b.written.Compare(a.written) })

	var newest codexEvent
	for _, file := range rollouts[:min(len(rollouts), codexLimitFiles)] {
		if file.written.Before(newest.Timestamp) {
			break
		}
		var searched int
		err := scanTranscriptTail(file.path, wholeFile, func(line []byte) bool {
			if event, ok := codexUsageEvent(line); ok && event.Payload.Type == "token_count" {
				if !event.Timestamp.After(newest.Timestamp) {
					return true
				}
				if limits := event.Payload.Limits; limits != nil && limits.ID == "codex" {
					newest = event
					return true
				}
			}
			searched += len(line)
			return searched >= codexLimitBytes
		})
		if !errors.Is(err, fs.ErrNotExist) {
			errs = errors.Join(errs, err)
		}
	}

	if newest.Payload.Limits == nil {
		return usageLimits{}, errs
	}
	return newest.Payload.Limits.windows(now), errs
}

// windows finds the windows by their length. One has no value after its reset.
func (l codexLimits) windows(now time.Time) usageLimits {
	var limits usageLimits
	for _, window := range []*codexWindow{l.Primary, l.Secondary} {
		if window == nil || window.ResetsAt <= now.Unix() {
			continue
		}
		value := limitWindow{Percent: window.Percent, ResetsAt: time.Unix(window.ResetsAt, 0)}
		switch window.Minutes {
		case 5 * 60:
			limits.FiveHours = &value
		case 7 * 24 * 60:
			limits.Week = &value
		}
	}
	return limits
}
