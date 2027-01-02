package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestUsageOnPanePage shows the model, the effort and the context above both views
// of a conversation, from the status line of Claude Code or else from its
// transcript, with a link to what is missing. A pane without a known conversation
// has none of it.
func TestUsageOnPanePage(t *testing.T) {
	bin := filepath.Join(installStandIns(t), "bin")
	claudePane := startTmux(t, "env", filepath.Join(bin, "claude"))
	codexPane := splitWindow(t, claudePane, "env", filepath.Join(bin, "codex"))
	claude := waitForAgent(t, claudePane, "claude", 0)
	waitForAgent(t, codexPane, "codex", 0)

	a := installAgents(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	lockThread(t, a.codex, talk)
	writeRollout(
		t,
		a.codex,
		talk,
		codexMetaLine(
			talk,
			`"cli"`,
		),
		turnContext("gpt-a", `,"effort":"high"`),
		tokenCount(usageNow, 62000, 212000, "null"),
	)

	shared := &snapshots{}
	for _, pane := range []string{claudePane, codexPane} {
		if page := openPane(
			t,
			shared,
			pane,
		); strings.Contains(page, `class="info"`) ||
			strings.Contains(page, "status line") {
			t.Errorf("usage of an unknown conversation in %s", page)
		}
	}

	writeSessionFile(
		t,
		a.list,
		fmt.Sprintf(`[{"pid":%d,"sessionId":"one","kind":"interactive","status":"idle"}]`, claude.pid),
	)
	answer := assistantBlocks("2026-11-04T05:02:00Z", map[string]any{"type": "text", "text": "Fine."})
	answer["effort"] = "low"
	answer["message"].(map[string]any)["model"] = "<b>example</b>"
	answer["message"].(map[string]any)["usage"] = map[string]any{"cache_read_input_tokens": 83600}
	writeSessionFile(t, filepath.Join(a.claude, "projects", "widgets", "one.jsonl"), record(t, answer)+"\n")
	runTmux(t, "select-pane", "-t", codexPane, "-T", shortID(talk))
	expire(shared)

	const link = `href="https://github.com/Ch00k/reeve/blob/main/docs/setup.md#status-line-of-claude-code"`
	page := openPane(t, shared, claudePane)
	requireInOrder(
		t,
		page,
		`<div class="info"><span>&lt;b&gt;example&lt;/b&gt;, low</span><span>Context <b>84k</b> tokens</span></div>`,
		link,
		"Fine.",
	)
	if strings.Contains(page, "<progress") {
		t.Errorf("a share of an unknown size in %s", page)
	}
	if page := get(shared, paneAddress(claudePane)+"?view=screen").Body.String(); strings.Contains(page, link) {
		t.Errorf("a link above the screen in %s", page)
	}

	// The status line is set up, but has not reported this session yet.
	store(t, statusInput(t, "other", nil), time.Now())
	page = openPane(t, shared, claudePane)
	requireInOrder(t, page, "Context <b>84k</b> tokens", "Fine.")
	if strings.Contains(page, link) {
		t.Errorf("a link although another session is reported in %s", page)
	}

	page = openPane(t, shared, codexPane)
	requireInOrder(
		t,
		page,
		`<div class="info"><span>gpt-a, high</span><span>Context</span><progress class="meter" max="100" value="25" aria-hidden="true"></progress><b>25%</b>`,
	)
	if strings.Contains(page, link) {
		t.Errorf("a link for Claude Code in %s", page)
	}

	// The page doesn't wait for the next snapshot.
	hold(shared)
	store(
		t,
		statusInput(t, "one", map[string]any{"context_window": map[string]any{"used_percentage": 79.6}}),
		time.Now(),
	)
	for _, path := range []string{"", "/updates", "?view=screen"} {
		page = get(shared, paneAddress(claudePane)+path).Body.String()
		requireInOrder(
			t,
			page,
			`<div class="info"><span>Example 1, high</span><span>Context</span><progress class="meter high" max="100" value="80"`,
		)
		if strings.Contains(page, link) {
			t.Errorf("a link to set up the status line in %s", page)
		}
	}
}

// TestUnreadableUsage shows once that the data of a conversation can't be read, and
// goes on updating the page.
func TestUnreadableUsage(t *testing.T) {
	pane := startTmux(t, "env", filepath.Join(installStandIns(t), "bin", "claude"))
	claude := waitForAgent(t, pane, "claude", 0)
	writeScreen(t, pane, "Run make?")
	a := installAgents(t)
	writeSessionFile(
		t,
		a.list,
		fmt.Sprintf(`[{"pid":%d,"sessionId":"one","kind":"interactive","status":"waiting"}]`, claude.pid),
	)
	t.Setenv("XDG_STATE_HOME", filepath.Join(a.calls, "state"))

	w := get(&snapshots{}, paneAddress(pane)+"/updates")
	page := w.Body.String()
	requireInOrder(t, page, `role="alert"`, "not a directory", "Run make?")
	if w.Code != http.StatusOK || strings.Count(page, `role="alert"`) != 1 || strings.Contains(page, `class="info"`) {
		t.Errorf("status %d, %s", w.Code, page)
	}
}

// TestLimitsOnSessionsPage shows the limits of each profile of Claude Code and of
// Codex above the sessions. A profile that is in use without a status line has a
// link instead.
func TestLimitsOnSessionsPage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	codex := t.TempDir()
	t.Setenv("CODEX_HOME", codex)

	profile := func(name string) string { return filepath.Join(home, name) }
	listed := sessionsMsg{
		profiles: []string{
			profile(".claude"),
			profile(".claude-work"),
			profile(".claude-new"),
			profile(".claude-unused"),
		},
		sessions: []Session{
			{ConfigDir: profile(".claude"), SessionID: "one"}, {ConfigDir: profile(".claude-work"), SessionID: "one"},
			{ConfigDir: profile(".claude-new"), SessionID: "one"}, {Codex: true, ConfigDir: codex, SessionID: talk},
		},
	}
	t.Setenv("CLAUDE_CONFIG_DIR", profile(".claude"))
	store(
		t,
		statusInput(t, "one", map[string]any{"rate_limits": reportedLimits(42, 110*time.Minute, 84, 53*time.Hour)}),
		usageNow,
	)
	// This profile has a status line, but its account has no limits.
	t.Setenv("CLAUDE_CONFIG_DIR", profile(".claude-work"))
	store(t, statusInput(t, "one", map[string]any{"rate_limits": nil}), usageNow)
	writeRollout(t, codex, talk, tokenCount(usageNow, 20000, 212000,
		fmt.Sprintf(`{"limit_id":"codex","primary":%s}`, codexWindowJSON(36, 10080, 30*time.Minute))))

	limits, err := readLimits(listed, usageNow)
	if err != nil {
		t.Fatal(err)
	}
	got := renderSessions(t, sessionsPart{Limits: newLimitsViews(limits, usageNow)})
	requireInOrder(
		t,
		got,
		"<dt>Claude</dt><dd><span>5h</span><progress",
		`class="meter" max="100" value="42"`,
		"</progress><b>42%</b><small>1h50m left</small></dd>",
		"<dd><span>week</span><progress",
		`class="meter high" max="100" value="84"`,
		"</progress><b>84%</b><small>2d5h left</small></dd>",
		`<dt>Claude new</dt><dd class="unset">`,
		`href="https://github.com/Ch00k/reeve/blob/main/docs/setup.md#status-line-of-claude-code"`,
		"<dt>Codex</dt><dd></dd><dd><span>week</span>",
		"<b>36%</b><small>30m left</small></dd>",
	)
	if count := strings.Count(got, "<dt>"); count != 3 {
		t.Errorf("limits of %d agents in %s", count, got)
	}

	for configDir, want := range map[string]string{
		profile(".claude"): "Claude", profile(".claude-work"): "Claude work", "/config/team": "Claude team",
	} {
		if got := profileLabel(configDir); got != want {
			t.Errorf("label of %s: %q", configDir, got)
		}
	}
}

// TestCodexLimitsOnSessionsPage shows the limits of Codex until they reset, and the
// error if they can't be read.
func TestCodexLimitsOnSessionsPage(t *testing.T) {
	a := installAgents(t)
	now := time.Now()
	// Half a minute more, so that the time left can't drop to the next minute.
	resetsAt := func(left time.Duration) int64 { return now.Add(left + 30*time.Second).Unix() }
	writeRollout(t, a.codex, talk, tokenCount(now, 20000, 212000, fmt.Sprintf(
		`{"limit_id":"codex","primary":{"used_percent":42,"window_minutes":300,"resets_at":%d},`+
			`"secondary":{"used_percent":79.6,"window_minutes":10080,"resets_at":%d}}`,
		resetsAt(110*time.Minute),
		resetsAt(53*time.Hour),
	)))
	page := openPage(t, &snapshots{})
	requireInOrder(
		t,
		page,
		"<dt>Codex</dt><dd><span>5h</span><progress",
		`class="meter" max="100" value="42"`,
		"</progress><b>42%</b><small>1h50m left</small></dd>",
		"<dd><span>week</span><progress",
		`class="meter high" max="100" value="80"`,
		"</progress><b>80%</b><small>2d5h left</small></dd>",
	)

	// The window of 5 hours resets after the limits were read.
	accounts, err := readLimits(sessionsMsg{}, now)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("limits %v, %v", accounts, err)
	}
	if windows := newLimitsViews(accounts, now.Add(2*time.Hour))[0].Windows; windows[0] != nil || windows[1] == nil {
		t.Errorf("windows after a reset: %v", windows)
	}
	if views := newLimitsViews(accounts, now.Add(54*time.Hour)); len(views) != 0 {
		t.Errorf("limits after all resets: %v", views)
	}

	// An account without a window of 5 hours.
	writeRollout(t, a.codex, talk, tokenCount(now, 20000, 212000, fmt.Sprintf(
		`{"limit_id":"codex","primary":{"used_percent":36,"window_minutes":10080,"resets_at":%d}}`,
		resetsAt(time.Hour),
	)))
	requireInOrder(t, openPage(t, &snapshots{}), "<dt>Codex</dt><dd></dd><dd><span>week</span>", "<b>36%</b>")

	t.Setenv("CODEX_HOME", t.TempDir())
	writeSessionFile(t, filepath.Join(os.Getenv("CODEX_HOME"), "sessions"), "")
	requireInOrder(t, openPage(t, &snapshots{}), `role="alert"`, "sessions: not a directory")
}

// TestLimitsWithoutAgents shows nothing above the sessions if no agent has limits,
// and the error if they can't be read.
func TestLimitsWithoutAgents(t *testing.T) {
	a := installAgents(t)
	if page := openPage(t, &snapshots{}); strings.Contains(page, "<dl") || strings.Contains(page, `role="alert"`) {
		t.Errorf("unexpected limits in %s", page)
	}

	state := filepath.Join(t.TempDir(), "state")
	writeSessionFile(t, filepath.Join(state, "reeve", "statusline"), "")
	t.Setenv("XDG_STATE_HOME", state)
	requireInOrder(t, openPage(t, &snapshots{}), `role="alert"`, "statusline: not a directory")
	if _, err := os.Stat(a.codex); err == nil {
		t.Error("the page has created the directory of Codex")
	}
}
