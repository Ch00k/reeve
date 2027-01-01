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
// of a conversation. A pane without a known conversation has none of it.
func TestUsageOnPanePage(t *testing.T) {
	bin := filepath.Join(installStandIns(t), "bin")
	claudePane := startTmux(t, "env", filepath.Join(bin, "claude"))
	codexPane := splitWindow(t, claudePane, "env", filepath.Join(bin, "codex"))
	claude := waitForAgent(t, claudePane, "claude", 0)
	waitForAgent(t, codexPane, "codex", 0)

	a := installAgents(t)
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
		tokenCount(usageNow, 171200, 212000, "null"),
	)

	shared := &snapshots{}
	for _, pane := range []string{claudePane, codexPane} {
		if page := openPane(t, shared, pane); strings.Contains(page, `class="info"`) {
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

	page := openPane(t, shared, claudePane)
	requireInOrder(
		t,
		page,
		`<div class="info"><span>&lt;b&gt;example&lt;/b&gt;, low</span><span>Context <b>84k</b> tokens</span></div>`,
		"Fine.",
	)
	if strings.Contains(page, "<progress") {
		t.Errorf("a share of an unknown size in %s", page)
	}

	openPane(t, shared, codexPane)
	for _, path := range []string{"", "/updates", "?view=screen"} {
		requireInOrder(
			t,
			get(shared, paneAddress(codexPane)+path).Body.String(),
			`<div class="info"><span>gpt-a, high</span><span>Context <b class="hi">80%</b></span><progress class="meter" max="100" value="80" aria-hidden="true">`,
		)
	}
}

// TestUnreadableUsage shows that the model and the context of a conversation can't
// be read, and goes on updating the page.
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
	transcript := filepath.Join(a.claude, "projects", "widgets", "one.jsonl")
	writeSessionFile(t, transcript, record(t, userText("hello", "2026-11-04T05:01:00Z"))+"\n")
	shared := &snapshots{}
	openPane(t, shared, pane)
	hold(shared)
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}

	w := get(shared, paneAddress(pane)+"/updates")
	page := w.Body.String()
	requireInOrder(t, page, `role="alert"`, "no such file", "Run make?")
	if w.Code != http.StatusOK || strings.Contains(page, `class="info"`) {
		t.Errorf("status %d, %s", w.Code, page)
	}
}

// TestLimitsOnSessionsPage shows the limits above the sessions, or nothing if no
// agent has any, and the error if they can't be read.
func TestLimitsOnSessionsPage(t *testing.T) {
	a := installAgents(t)
	if page := openPage(t, &snapshots{}); strings.Contains(page, "<dl") || strings.Contains(page, `role="alert"`) {
		t.Errorf("unexpected limits in %s", page)
	}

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
		"<dt>Codex</dt><dd><span>5 hours</span><b>42%</b><progress",
		`value="42"`,
		"<small>resets in 1h50m</small></dd>",
		`<dd><span>Week</span><b class="hi">80%</b><progress`,
		`value="80"`,
		"<small>resets in 2d5h</small></dd>",
	)

	// The window of 5 hours resets after the limits were read.
	accounts, err := readLimits(now)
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
	requireInOrder(t, openPage(t, &snapshots{}), "<dt>Codex</dt><dd></dd><dd><span>Week</span><b>36%</b>")

	t.Setenv("CODEX_HOME", t.TempDir())
	writeSessionFile(t, filepath.Join(os.Getenv("CODEX_HOME"), "sessions"), "")
	requireInOrder(t, openPage(t, &snapshots{}), `role="alert"`, "sessions: not a directory")
}
