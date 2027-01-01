package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// highShare is the percentage from which a share is highlighted.
const highShare = 80

// shareView is a used share in percent.
type shareView int

func (s shareView) High() bool {
	return s >= highShare
}

// usageView is the model and the context of a conversation. Context is nil if its
// share is not known, and Tokens then says how much is used, if that is known.
type usageView struct {
	Model   string
	Context *shareView
	Tokens  string
	// LacksStatusLine is set if Claude Code reports no session of the profile.
	LacksStatusLine bool
	Error           error
}

func newUsageView(session Session) usageView {
	usage, reported, err := session.usage()
	view := usageView{Model: usage.Model, Error: err}
	if !reported && err == nil {
		// The page of the sessions shows an error of other sessions' files.
		_, found, err := claudeAccountLimits(session.ConfigDir, time.Now())
		view.LacksStatusLine = !found && err == nil
	}
	if usage.Effort != "" {
		view.Model += ", " + usage.Effort
	}
	switch {
	case usage.Share != nil:
		share := shareView(wholePercent(*usage.Share))
		view.Context = &share
	case usage.Tokens > 0:
		view.Tokens = fmt.Sprintf("%dk", (usage.Tokens+500)/1000)
	}
	return view
}

// accountLimits are the limits of an agent, for Claude Code those of a profile.
type accountLimits struct {
	agent string
	usageLimits
	// lacksStatusLine is set if Claude Code doesn't report the limits of a
	// profile that is in use.
	lacksStatusLine bool
}

// readLimits reads the limits of the agents that have some, or that could show
// them.
func readLimits(listed sessionsMsg, now time.Time) ([]accountLimits, error) {
	var accounts []accountLimits
	var errs error
	add := func(account accountLimits) {
		if account.FiveHours != nil || account.Week != nil || account.lacksStatusLine {
			accounts = append(accounts, account)
		}
	}

	for _, profile := range listed.profiles {
		limits, reported, err := claudeAccountLimits(profile, now)
		errs = errors.Join(errs, err)
		inUse := slices.ContainsFunc(
			listed.sessions,
			func(s Session) bool { return !s.Codex && s.ConfigDir == profile },
		)
		add(accountLimits{profileLabel(profile), limits, inUse && !reported && err == nil})
	}

	home, _ := os.UserHomeDir()
	if home == "" && os.Getenv("CODEX_HOME") == "" {
		return accounts, errs
	}
	limits, err := codexAccountLimits(codexDir(home), now)
	add(accountLimits{agent: "Codex", usageLimits: limits})
	return accounts, errors.Join(errs, err)
}

// profileLabel names a profile of Claude Code by its source, for example
// "Claude work" for claude-work.
func profileLabel(configDir string) string {
	name := strings.TrimPrefix(Session{ConfigDir: configDir}.source(), "claude")
	return strings.TrimSpace("Claude " + strings.TrimLeft(name, "-/"))
}

// limitsView has the windows of an agent's limits. One without a value is nil.
type limitsView struct {
	Agent           string
	Windows         []*windowLimitView
	LacksStatusLine bool
}

type windowLimitView struct {
	Name     string
	Used     shareView
	ResetsIn string
}

func newLimitsViews(accounts []accountLimits, now time.Time) []limitsView {
	var views []limitsView
	for _, account := range accounts {
		view := limitsView{Agent: account.agent, LacksStatusLine: account.lacksStatusLine}
		known := account.lacksStatusLine
		for _, window := range []struct {
			name  string
			value *limitWindow
		}{{"5 hours", account.FiveHours}, {"Week", account.Week}} {
			// A window can have reset since the limits were read.
			if window.value == nil || !window.value.ResetsAt.After(now) {
				view.Windows = append(view.Windows, nil)
				continue
			}
			known = true
			view.Windows = append(view.Windows, &windowLimitView{
				Name:     window.name,
				Used:     shareView(wholePercent(window.value.Percent)),
				ResetsIn: formatAge(now, window.value.ResetsAt),
			})
		}
		if known {
			views = append(views, view)
		}
	}
	return views
}
