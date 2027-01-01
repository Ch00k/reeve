package main

import (
	"fmt"
	"os"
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
	Error   error
}

func newUsageView(session Session) usageView {
	usage, err := session.usage()
	view := usageView{Model: usage.Model, Error: err}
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

// accountLimits are the limits of an agent.
type accountLimits struct {
	agent string
	usageLimits
}

// readLimits reads the limits of the agents that have some. The transcripts of
// Claude Code don't have them.
func readLimits(now time.Time) ([]accountLimits, error) {
	home, _ := os.UserHomeDir()
	if home == "" && os.Getenv("CODEX_HOME") == "" {
		return nil, nil
	}
	limits, err := codexAccountLimits(codexDir(home), now)
	if limits == (usageLimits{}) {
		return nil, err
	}
	return []accountLimits{{"Codex", limits}}, err
}

// limitsView has the windows of an agent's limits. One without a value is nil.
type limitsView struct {
	Agent   string
	Windows []*windowLimitView
}

type windowLimitView struct {
	Name     string
	Used     shareView
	ResetsIn string
}

func newLimitsViews(accounts []accountLimits, now time.Time) []limitsView {
	var views []limitsView
	for _, account := range accounts {
		view := limitsView{Agent: account.agent}
		var known bool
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
