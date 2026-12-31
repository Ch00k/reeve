package main

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// tableWidth is the width the columns take with their padding.
func tableWidth(widths [columnCount]int) int {
	total := int(columnCount) * cellPadding
	for _, w := range widths {
		total += w
	}
	return total
}

// resized is m after the terminal changed to width columns.
func resized(t *testing.T, m model, width int) model {
	t.Helper()

	return update(t, m, tea.WindowSizeMsg{Width: width, Height: 30})
}

// TestRows shows each session's kind, state, name, directory with the home
// directory shortened, title and age.
func TestRows(t *testing.T) {
	recent := interactive
	recent.StartedAt = time.Now().Add(-(3*time.Hour + 12*time.Minute + 30*time.Second)).UnixMilli()
	m := sizedModel(t, recent, background)

	rows := m.rows(m.columnWidths())

	want := [][]string{
		{"interactive", "idle", "claude", "tmp-4f", "~/tmp", "Fix the login form", "3h12m"},
		{"background", "blocked", "claude", "Clarify item", "/srv/docs", "", "1d2h"},
	}
	for i := range want {
		if strings.Join(rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("row %d = %q, want %q", i, rows[i], want[i])
		}
	}
}

// TestColumnWidthsFillScreen makes each column as wide as its widest value or
// title and gives the rest of the frame's inside to the title column.
func TestColumnWidthsFillScreen(t *testing.T) {
	m := sizedModel(t, interactive, background)

	widths := m.columnWidths()

	want := [columnCount]int{
		len("interactive"),
		len("blocked"),
		len("claude"),
		len("Clarify item"),
		len("DIRECTORY"),
		0,
		len("3h12m"),
	}
	want[titleColumn] = 160 - 2 - tableWidth(want)
	if widths != want {
		t.Errorf("widths %v, want %v", widths, want)
	}
}

// TestColumnsWidenForNewSession fits the columns to a session that appears
// with a longer name and directory, leaving its values whole while the
// screen has room.
func TestColumnsWidenForNewSession(t *testing.T) {
	m := sizedModel(t, interactive)
	newcomer := background
	newcomer.Name = "a considerably longer session name"
	newcomer.Cwd = "/srv/a/much/deeper/working/directory"

	m = update(t, m, sessionsMsg{sessions: []Session{interactive, newcomer}})

	widths := m.columnWidths()
	row := m.rows(widths)[1]
	if row[nameColumn] != newcomer.Name || row[dirColumn] != newcomer.Cwd {
		t.Errorf("row %q, want the whole name and directory", row)
	}
	if widths[nameColumn] < len(newcomer.Name) || widths[dirColumn] < len(newcomer.Cwd) {
		t.Errorf("widths %v too narrow for the new session", widths)
	}
}

// TestColumnWidthsShrinkWidest narrows the widest of the title, directory and
// name columns first when the values do not fit, so the table still fills
// its frame.
func TestColumnWidthsShrinkWidest(t *testing.T) {
	long := interactive
	long.Name = strings.Repeat("n", 30)
	long.Cwd = "/srv/" + strings.Repeat("d", 45)
	long.Title = strings.Repeat("t", 60)
	m := resized(t, sizedModel(t, long), 130)

	widths := m.columnWidths()

	if got := tableWidth(widths); got != 128 {
		t.Errorf("table is %d wide, want 128", got)
	}
	// 30+50+60 values in 128-14-(11+5+6+5) columns: the title and directory
	// shrink to the name's width, then all three shrink alike.
	if widths[nameColumn] != 29 || widths[dirColumn] != 29 || widths[titleColumn] != 29 {
		t.Errorf("name, directory and title widths %d, %d, %d; want 29 each",
			widths[nameColumn], widths[dirColumn], widths[titleColumn])
	}
}

// TestColumnWidthsStopAtMinimum leaves the shrinking columns at
// minShrunkWidth on the narrowest screen that fits all columns.
func TestColumnWidthsStopAtMinimum(t *testing.T) {
	profile := interactive
	profile.ConfigDir = "/home/u/.claude-work"
	profile.Status, profile.WaitingFor = "waiting", "permission prompt"
	m := resized(t, sizedModel(t, profile, background), 72)

	widths := m.columnWidths()

	for _, c := range shrinkOrder {
		if widths[c] != minShrunkWidth {
			t.Errorf("%s is %d wide, want %d", columnTitles[c], widths[c], minShrunkWidth)
		}
	}
}

// TestNarrowTable keeps the source and name visible without wrapping the header.
func TestNarrowTable(t *testing.T) {
	profile := interactive
	profile.ConfigDir = "/home/u/.claude-work"
	for _, width := range []int{40, 60, 70} {
		m := resized(t, sizedModel(t, profile, background), width)
		lines := renderedLines(m)
		if len(lines) != 30 || !strings.Contains(lines[1], "SOURCE") || !strings.Contains(lines[1], "NAME") {
			t.Errorf("width %d: got %d lines and header %q", width, len(lines), lines[1])
		}
	}
}

// TestResizeRefitsTable lays the table out again for a new terminal width,
// as a resized window or tmux pane reports it, keeping the framed header
// within the screen and the age column at the frame's right side.
func TestResizeRefitsTable(t *testing.T) {
	m := sizedModel(t, interactive, background)

	for _, width := range []int{200, 90, 160} {
		m = resized(t, m, width)

		header := renderedLines(m)[1]
		if got := ansi.StringWidth(header); got != width {
			t.Errorf("width %d: header is %d wide", width, got)
		}
		inside := strings.TrimSuffix(header, frameBorder.Right)
		if !strings.HasSuffix(strings.TrimRight(inside, " "), "AGE") {
			t.Errorf("width %d: header %q does not end with AGE", width, header)
		}
	}
}

// TestDirectoryCutAtStart keeps the end of a directory too long for its
// column.
func TestDirectoryCutAtStart(t *testing.T) {
	long := interactive
	long.Cwd = "/srv/" + strings.Repeat("d", 80) + "/project"
	m := resized(t, sizedModel(t, long), 100)

	widths := m.columnWidths()
	dir := m.rows(widths)[0][dirColumn]

	if len(dir) != widths[dirColumn] || !strings.HasPrefix(dir, "...") || !strings.HasSuffix(dir, "/project") {
		t.Errorf("directory %q in a %d-wide column", dir, widths[dirColumn])
	}
}

// TestSortSessions orders by each column's values, case-insensitively, an
// age by its length, reversed when descending, and the youngest first among
// equals.
func TestSortSessions(t *testing.T) {
	now := time.Now()
	sessions := []Session{
		{Name: "beta", Kind: "interactive", SessionID: "1", StartedAt: now.Add(-time.Hour).UnixMilli()},
		{Name: "Alpha", Kind: "background", SessionID: "2", StartedAt: now.Add(-3 * time.Hour).UnixMilli()},
		{Name: "gamma", Kind: "interactive", SessionID: "3", StartedAt: now.Add(-2 * time.Hour).UnixMilli()},
	}

	cases := []struct {
		column     column
		descending bool
		want       string
	}{
		{ageColumn, false, "beta,gamma,Alpha"},
		{ageColumn, true, "Alpha,gamma,beta"},
		{nameColumn, false, "Alpha,beta,gamma"},
		{nameColumn, true, "gamma,beta,Alpha"},
		{kindColumn, false, "Alpha,beta,gamma"},
		{kindColumn, true, "beta,gamma,Alpha"},
	}
	for _, c := range cases {
		m := model{sessions: append([]Session(nil), sessions...), sortColumn: c.column, sortDescending: c.descending}

		m.sortSessions()

		if got := sessionNames(m); got != c.want {
			t.Errorf("by %s (descending %v): %q, want %q", columnTitles[c.column], c.descending, got, c.want)
		}
	}
}

// TestShortenHome replaces only a leading home directory component.
func TestShortenHome(t *testing.T) {
	m := model{home: "/home/u"}

	for path, want := range map[string]string{
		"/home/u":       "~",
		"/home/u/tmp":   "~/tmp",
		"/home/user2/x": "/home/user2/x",
		"/srv":          "/srv",
	} {
		if got := m.shortenHome(path); got != want {
			t.Errorf("shortenHome(%q) = %q, want %q", path, got, want)
		}
	}
}

// TestTruncateLeft keeps the end of a long string within the width.
func TestTruncateLeft(t *testing.T) {
	if got := truncateLeft("~/projects/work/order-processing", 16); got != "...er-processing" {
		t.Errorf("got %q, want %q", got, "...er-processing")
	}
	if got := truncateLeft("~/tmp", 16); got != "~/tmp" {
		t.Errorf("got %q, want it unchanged", got)
	}
}

// TestFormatAge shows the two largest units of the time since the start, and
// nothing for an unknown start.
func TestFormatAge(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	for age, want := range map[time.Duration]string{
		45 * time.Second:                              "45s",
		12*time.Minute + 59*time.Second:               "12m",
		3*time.Hour + 12*time.Minute:                  "3h12m",
		2*24*time.Hour + 5*time.Hour + 59*time.Minute: "2d5h",
		-time.Second:                                  "0s",
	} {
		if got := formatAge(now.Add(-age), now); got != want {
			t.Errorf("formatAge(%v ago) = %q, want %q", age, got, want)
		}
	}
	if got := formatAge(time.Time{}, now); got != "" {
		t.Errorf("formatAge(zero) = %q, want empty", got)
	}
}

// TestProfileLabels distinguishes named and nested profiles on narrow screens.
func TestProfileLabels(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	work, other, nested := interactive, interactive, interactive
	work.ConfigDir = "/home/u/.claude-work"
	other.ConfigDir = "/home/u/.claude-other"
	nested.ConfigDir = "/home/u/team/.claude"
	m := resized(t, sizedModel(t, work, other, nested), 40)
	screen := strings.Join(renderedLines(m), "\n")

	for _, label := range []string{"work", "other", "team"} {
		if !strings.Contains(screen, label) {
			t.Errorf("missing %q in %s", label, screen)
		}
	}
}

// TestDistinctProfilePaths shows the parent directories of duplicate profile labels.
func TestDistinctProfilePaths(t *testing.T) {
	work, personal := interactive, interactive
	work.ConfigDir = "/work/.claude-team"
	personal.ConfigDir = "/personal/.claude-team"
	m := sizedModel(t, work, personal)
	m = resized(t, m, 40)
	rows := m.rows(m.columnWidths())
	if rows[0][sourceColumn] == rows[1][sourceColumn] {
		t.Errorf("profiles share label %q", m.cells(work)[sourceColumn])
	}
}

// TestWideProfile keeps the end of a profile label within the display cells.
func TestWideProfile(t *testing.T) {
	label := truncateLeft("claude/東京設計", 8)
	if ansi.StringWidth(label) > 8 || !strings.HasSuffix(label, "設計") {
		t.Errorf("profile label %q", label)
	}
}

// TestHiddenProfilePaths distinguishes a hidden profile from its visible sibling.
func TestHiddenProfilePaths(t *testing.T) {
	work, personal := interactive, interactive
	work.ConfigDir = "/home/u/.claude-team"
	personal.ConfigDir = "/home/u/claude-team"
	m := sizedModel(t, work, personal)
	if m.cells(work)[sourceColumn] == m.cells(personal)[sourceColumn] {
		t.Errorf("profiles share label %q", m.cells(work)[sourceColumn])
	}
}
