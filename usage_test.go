package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// usageNow is the current time in the tests of stored usage.
var usageNow = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

// percents writes the values of the windows of 5 hours and a week, with a dash
// for a missing one.
func percents(limits usageLimits) string {
	text := ""
	for _, window := range []*limitWindow{limits.FiveHours, limits.Week} {
		if window == nil {
			text += " -"
		} else {
			text += fmt.Sprintf(" %g", window.Percent)
		}
	}
	return text[1:]
}

// describe writes a usage in one line, with a dash for a missing share.
func describe(usage contextUsage) string {
	share := "-"
	if usage.Share != nil {
		share = fmt.Sprint(*usage.Share)
	}
	return fmt.Sprintf("%s/%s/%s/%d", usage.Model, usage.Effort, share, usage.Tokens)
}

// turnContext, appliedSettings and tokenCount are lines of a Codex transcript. The
// limits are the JSON of a token_count's rate_limits.
func turnContext(model, effort string) string {
	return fmt.Sprintf(`{"type":"turn_context","payload":{"cwd":"/srv","model":%q%s}}`, model, effort)
}

func appliedSettings(model, effort string) string {
	return fmt.Sprintf(
		`{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model":%q,"reasoning_effort":%q}}}`,
		model,
		effort,
	)
}

func tokenCount(at time.Time, tokens, window int, limits string) string {
	return fmt.Sprintf(
		`{"type":"event_msg","timestamp":%q,"payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":900000},`+
			`"last_token_usage":{"total_tokens":%d},"model_context_window":%d},"rate_limits":%s}}`,
		at.Format(time.RFC3339),
		tokens,
		window,
		limits,
	)
}

// noTokenCount is a token_count without any values.
func noTokenCount(at time.Time) string {
	return fmt.Sprintf(
		`{"type":"event_msg","timestamp":%q,"payload":{"type":"token_count","info":null,"rate_limits":null}}`,
		at.Format(time.RFC3339),
	)
}

// codexWindowJSON is a window of a limit that resets some time after usageNow.
func codexWindowJSON(percent float64, minutes int, left time.Duration) string {
	return fmt.Sprintf(
		`{"used_percent":%g,"window_minutes":%d,"resets_at":%d}`, percent, minutes, usageNow.Add(left).Unix(),
	)
}

// TestCodexUsage reads the last model, effort and context of a conversation. The
// share leaves out what every conversation starts with, as in Codex.
func TestCodexUsage(t *testing.T) {
	message := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":"Is it a \"token_count\"?"}}}`
	for name, test := range map[string]struct {
		lines []string
		want  string
	}{
		"turn": {
			[]string{turnContext("gpt-a", `,"effort":"high"`), tokenCount(usageNow, 62000, 212000, "null"), message},
			"gpt-a/high/25/0",
		},
		"changed model": {
			[]string{
				turnContext("gpt-a", `,"effort":"high"`), tokenCount(usageNow, 100000, 212000, "null"),
				turnContext("gpt-b", `,"effort":"low"`), tokenCount(usageNow, 21043, 258400, "null"), noTokenCount(usageNow),
			},
			"gpt-b/low/4/0",
		},
		"changed settings": {
			[]string{turnContext("gpt-a", `,"effort":"high"`), tokenCount(usageNow, 500, 212000, "null"), appliedSettings("gpt-c", "medium")},
			"gpt-c/medium/0/0",
		},
		"no effort":           {[]string{turnContext("gpt-a", ""), tokenCount(usageNow, 300000, 212000, "null")}, "gpt-a//100/0"},
		"empty context":       {[]string{turnContext("gpt-a", ""), tokenCount(usageNow, 62000, 212000, "null"), tokenCount(usageNow, 0, 212000, "null")}, "gpt-a//0/0"},
		"effort is null":      {[]string{turnContext("gpt-a", `,"effort":null`)}, "gpt-a//-/0"},
		"unknown context":     {[]string{turnContext("gpt-a", ""), tokenCount(usageNow, 50000, 0, "null")}, "gpt-a//-/0"},
		"nothing but a start": {nil, "//-/0"},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTranscript(t, append([]string{codexMetaLine(talk, `"cli"`)}, test.lines...)...)
			usage, err := codexUsage(path, map[string]string{talk: path})
			if got := describe(usage); err != nil || got != test.want {
				t.Errorf("got %s, want %s, %v", got, test.want, err)
			}
		})
	}
}

// TestCodexUsageAfterRewind takes what the newest file of a conversation lacks from
// the files before it, up to the message that the user went back to.
func TestCodexUsageAfterRewind(t *testing.T) {
	continued := func(base string, end int, lines ...string) string {
		meta := fmt.Sprintf(
			`{"type":"session_meta","payload":{"id":%q,"source":"cli","history_base":{"thread_id":%q,"end_byte_offset":%d}}}`,
			talk,
			base,
			end,
		)
		return writeTranscript(t, append([]string{meta}, lines...)...)
	}

	kept := []string{
		codexMetaLine(talk, `"cli"`),
		turnContext("gpt-a", ""),
		tokenCount(usageNow, 32000, 212000, "null"),
	}
	first := writeTranscript(
		t,
		append(kept, turnContext("gpt-dropped", ""), tokenCount(usageNow, 92000, 212000, "null"))...)
	files := map[string]string{talk: first}
	files["second"] = continued(talk, len(strings.Join(kept, "\n"))+1)
	files["third"] = continued("second", 100000, appliedSettings("gpt-b", "low"))

	for file, want := range map[string]string{"second": "gpt-a//10/0", "third": "gpt-b/low/10/0"} {
		usage, err := codexUsage(files[file], files)
		if got := describe(usage); err != nil || got != want {
			t.Errorf("%s file: got %s, want %s, %v", file, got, want, err)
		}
	}

	files["loop"] = continued("loop", 100000)
	if usage, err := codexUsage(files["loop"], files); err != nil || describe(usage) != "//-/0" {
		t.Errorf("a file that names itself: got %+v, %v", usage, err)
	}
}

// TestCodexAccountLimits takes the limits from the newest report of all
// conversations, which an idle one and a model with a limit of its own don't
// have. Windows are known by their length.
func TestCodexAccountLimits(t *testing.T) {
	const fiveHours, week = 300, 10080
	limits := func(id, primary, secondary string) string {
		return fmt.Sprintf(`{"limit_id":%q,"primary":%s,"secondary":%s}`, id, primary, secondary)
	}
	usual := limits("codex", codexWindowJSON(30, fiveHours, time.Hour), codexWindowJSON(60.4, week, 72*time.Hour))
	idle := limits("codex", codexWindowJSON(10, fiveHours, time.Hour), codexWindowJSON(50, week, 72*time.Hour))
	other := limits("codex_other", codexWindowJSON(99, fiveHours, time.Hour), codexWindowJSON(99, week, time.Hour))

	type report struct {
		ago time.Duration
		// limits is empty for a token_count that has none of its values.
		limits string
	}
	withoutAny := slices.Repeat([][]report{{{time.Minute, "null"}}}, codexLimitFiles)
	for name, test := range map[string]struct {
		// Each conversation has its reports, oldest first.
		conversations [][]report
		want          string
	}{
		"idle conversation": {[][]report{{{2 * time.Hour, idle}}, {{time.Minute, usual}}}, "30 60.4"},
		"other limit": {
			[][]report{{{2 * time.Hour, idle}}, {{time.Hour, usual}, {time.Minute, other}}},
			"30 60.4",
		},
		"without a window of 5 hours": {
			[][]report{{{time.Minute, limits("codex", codexWindowJSON(36, week, 72*time.Hour), "null")}}},
			"- 36",
		},
		"after a reset": {
			[][]report{{{time.Hour, limits("codex", codexWindowJSON(95, fiveHours, 0), codexWindowJSON(36, week, time.Hour))}}},
			"- 36",
		},
		"another length":               {[][]report{{{time.Hour, limits("codex", codexWindowJSON(5, 43200, 72*time.Hour), "null")}}}, "- -"},
		"later report without limits":  {[][]report{{{2 * time.Hour, idle}}, {{time.Hour, usual}, {time.Minute, "null"}}}, "30 60.4"},
		"conversation without any":     {[][]report{{{time.Hour, usual}}, {{time.Minute, "null"}}}, "30 60.4"},
		"report without any values":    {[][]report{{{time.Hour, usual}, {time.Minute, ""}}}, "30 60.4"},
		"reports of old conversations": {append([][]report{{{time.Hour, usual}}}, withoutAny...), "- -"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for i, reports := range test.conversations {
				var lines []string
				var last time.Time
				for _, report := range reports {
					last = usageNow.Add(-report.ago)
					line := noTokenCount(last)
					if report.limits != "" {
						line = tokenCount(last, 20000, 212000, report.limits)
					}
					lines = append(lines, line)
				}
				id := fmt.Sprintf("01a2b3c4-%04d-7abc-8def-0123456789ab", i)
				writeRollout(t, dir, id, lines...)
				path := filepath.Join(dir, "sessions", "2026", "11", "04", "rollout-2026-11-04T05-00-00-"+id+".jsonl")
				if err := os.Chtimes(path, last, last); err != nil {
					t.Fatal(err)
				}
			}

			got, err := codexAccountLimits(dir, usageNow)
			if err != nil || percents(got) != test.want {
				t.Errorf("got %s, want %s, %v", percents(got), test.want, err)
			}
		})
	}

	if got, err := codexAccountLimits(t.TempDir(), usageNow); err != nil || percents(got) != "- -" {
		t.Errorf("without Codex: %s, %v", percents(got), err)
	}

	dir := t.TempDir()
	last := tokenCount(usageNow, 20000, 212000, usual)
	writeRollout(t, dir, talk, last, strings.Repeat("x", codexLimitBytes), tokenCount(usageNow, 20000, 212000, other))
	if got, err := codexAccountLimits(dir, usageNow); err != nil || percents(got) != "- -" {
		t.Errorf("report too far back: %s, %v", percents(got), err)
	}

	dir = filepath.Join(t.TempDir(), "codex[1]")
	writeRollout(t, dir, talk, last)
	if err := os.Rename(
		filepath.Join(dir, "sessions", "2026", "11", "04"),
		filepath.Join(dir, "archived_sessions"),
	); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "archived_sessions", "rollout-copy.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := codexAccountLimits(dir, usageNow); err != nil || percents(got) != "30 60.4" {
		t.Errorf("archived conversation: %s, %v", percents(got), err)
	}
}

// statusInput is what Claude Code passes to a status line. The changes replace
// some of its fields.
func statusInput(t *testing.T, session string, changes map[string]any) string {
	t.Helper()
	input := map[string]any{
		"session_id":      session,
		"session_name":    "Secret name",
		"transcript_path": "/srv/secret.jsonl",
		"cwd":             "/srv/secret",
		"model":           map[string]any{"id": "claude-example-1", "display_name": "Example 1"},
		"effort":          map[string]any{"level": "high"},
		"context_window": map[string]any{
			"total_input_tokens":   84000,
			"context_window_size":  200000,
			"used_percentage":      42,
			"remaining_percentage": 58,
		},
		"rate_limits": reportedLimits(23.5, time.Hour, 41, 48*time.Hour),
	}
	for name, value := range changes {
		if value == nil {
			delete(input, name)
		} else {
			input[name] = value
		}
	}
	return record(t, input)
}

// reportedLimits are the rate_limits of a status line's input. The windows reset
// some time after usageNow.
func reportedLimits(
	fiveHours float64,
	fiveHoursLeft time.Duration,
	week float64,
	weekLeft time.Duration,
) map[string]any {
	window := func(percent float64, left time.Duration) map[string]any {
		return map[string]any{"used_percentage": percent, "resets_at": usageNow.Add(left).Unix()}
	}
	return map[string]any{"five_hour": window(fiveHours, fiveHoursLeft), "seven_day": window(week, weekLeft)}
}

// useProfile sets the profile of the status line's Claude Code and returns its
// directory. Nothing is stored in the directory for state yet.
func useProfile(t *testing.T) string {
	t.Helper()
	profile := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	return profile
}

func store(t *testing.T, input string, now time.Time) {
	t.Helper()
	if err := storeClaudeUsage([]byte(input), now); err != nil {
		t.Fatal(err)
	}
}

// storedFiles returns the paths of all files with stored usage.
func storedFiles(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "reeve", "statusline", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// TestStoredStatusLine stores only the values that the pages show, in a file that
// nobody else can read, and reads them again.
func TestStoredStatusLine(t *testing.T) {
	profile := useProfile(t)
	store(t, statusInput(t, "one", nil), usageNow)

	files := storedFiles(t)
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	for path, want := range map[string]os.FileMode{files[0]: 0o600, filepath.Dir(files[0]): 0o700} {
		if info, err := os.Stat(path); err != nil {
			t.Error(err)
		} else if info.Mode().Perm() != want {
			t.Errorf("%s: %v", path, info.Mode())
		}
	}
	content, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	expected := `{"model":"Example 1","effort":"high","context_percent":42,"limits":{
		"five_hours":{"used_percent":23.5,"resets_at":"2026-11-04T13:00:00Z","changed_at":"2026-11-04T12:00:00Z"},
		"week":{"used_percent":41,"resets_at":"2026-11-06T12:00:00Z","changed_at":"2026-11-04T12:00:00Z"}}}`
	if json.Unmarshal(content, &got) != nil || json.Unmarshal([]byte(expected), &want) != nil ||
		fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("stored %s", content)
	}

	usage, reported, err := Session{ConfigDir: profile, SessionID: "one"}.usage()
	if err != nil || !reported || describe(usage) != "Example 1/high/42/0" {
		t.Errorf("got %s, %t, %v", describe(usage), reported, err)
	}

	// A model without effort, before its first answer.
	store(t, statusInput(t, "one", map[string]any{
		"model": map[string]any{
			"id": "claude-example-2",
		},
		"effort":         nil,
		"context_window": map[string]any{"used_percentage": nil},
	}), usageNow)
	usage, _, err = Session{ConfigDir: profile, SessionID: "one"}.usage()
	if err != nil || describe(usage) != "claude-example-2//-/0" {
		t.Errorf("changed model: got %s, %v", describe(usage), err)
	}

	for _, input := range []string{"", "{}", `{"session_id":"../one"}`, `{"session_id":"one/../two"}`} {
		if err := storeClaudeUsage([]byte(input), usageNow); err == nil {
			t.Errorf("stored %q", input)
		}
	}
	if files := storedFiles(t); len(files) != 1 {
		t.Errorf("files %v", files)
	}
}

// TestProfilesAreApart keeps the same session in two profiles apart, with the
// limits of each. A link to a profile is the same profile.
func TestProfilesAreApart(t *testing.T) {
	first := useProfile(t)
	store(t, statusInput(t, "one", nil), usageNow)
	second := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", second)
	store(t, statusInput(t, "one", map[string]any{
		"effort": map[string]any{"level": "low"}, "rate_limits": reportedLimits(70, time.Hour, 80, time.Hour),
	}), usageNow)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(second, link); err != nil {
		t.Fatal(err)
	}

	for profile, want := range map[string]string{first: "high 23.5 41", second: "low 70 80", link: "low 70 80"} {
		usage, _, usageErr := Session{ConfigDir: profile, SessionID: "one"}.usage()
		limits, found, err := claudeAccountLimits(profile, usageNow)
		if got := usage.Effort + " " + percents(limits); usageErr != nil || err != nil || !found || got != want {
			t.Errorf("got %s, want %s, %v, %v", got, want, usageErr, err)
		}
	}
	if limits, found, err := claudeAccountLimits(
		t.TempDir(),
		usageNow,
	); found || err != nil ||
		percents(limits) != "- -" {
		t.Errorf("unused profile: %s, %t, %v", percents(limits), found, err)
	}
}

// TestIdleSessionLimits shows the value that changed last, while an idle session
// goes on repeating an old one, also if it is stored for the first time after the
// current one. None counts after its reset.
func TestIdleSessionLimits(t *testing.T) {
	profile := useProfile(t)
	require := func(now time.Time, want string) {
		t.Helper()
		limits, _, err := claudeAccountLimits(profile, now)
		if got := percents(limits); err != nil || got != want {
			t.Errorf("got %s, want %s, %v", got, want, err)
		}
	}
	report := func(session string, limits map[string]any, now time.Time) {
		t.Helper()
		changes := map[string]any{"rate_limits": nil}
		if limits != nil {
			changes["rate_limits"] = limits
		}
		store(t, statusInput(t, session, changes), now)
	}

	old := reportedLimits(20, time.Hour, 50, 48*time.Hour)
	report("idle", old, usageNow.Add(-3*time.Minute))
	report("busy", reportedLimits(30, time.Hour, 50, 48*time.Hour), usageNow.Add(-2*time.Minute))
	report("idle", old, usageNow.Add(-time.Minute))
	require(usageNow, "30 50")

	// A resumed session has no limits before its first answer.
	report("busy", nil, usageNow)
	require(usageNow, "30 50")
	require(usageNow.Add(time.Hour), "- 50")

	// These sessions are stored for the first time, with the value before the current
	// one, and with the last one before the reset.
	report("idle-before", reportedLimits(25, time.Hour, 50, 48*time.Hour), usageNow)
	require(usageNow, "30 50")
	report("busy", reportedLimits(1, 6*time.Hour, 51, 48*time.Hour), usageNow)
	report("idle-since-reset", reportedLimits(99, time.Hour, 51, 48*time.Hour), usageNow.Add(time.Minute))
	require(usageNow.Add(time.Minute), "1 51")
	report("new", reportedLimits(2, 6*time.Hour, 51, 48*time.Hour), usageNow.Add(2*time.Minute))
	require(usageNow.Add(2*time.Minute), "2 51")

	require(usageNow.Add(48*time.Hour), "- -")

	// A session goes on in another account, whose windows reset earlier. It is resumed
	// after that, when the other account's windows have not reset yet.
	report("new", reportedLimits(10, 3*time.Hour, 5, 24*time.Hour), usageNow.Add(3*time.Minute))
	require(usageNow.Add(3*time.Minute), "10 5")
	report("new", nil, usageNow.Add(4*time.Hour))
	require(usageNow.Add(4*time.Hour), "- 5")
}

// TestOldStatusLineData deletes the files of all profiles that were not written
// for more than 8 days, once a session is stored for the first time.
func TestOldStatusLineData(t *testing.T) {
	useProfile(t)
	store(t, statusInput(t, "old", nil), usageNow)
	old := storedFiles(t)[0]
	interrupted := old + ".123"
	writeSessionFile(t, interrupted, "")
	store(t, statusInput(t, "recent", nil), usageNow)
	for _, path := range storedFiles(t) {
		written := usageNow.Add(-7 * 24 * time.Hour)
		if path == old || path == interrupted {
			written = usageNow.Add(-9 * 24 * time.Hour)
		}
		if err := os.Chtimes(path, written, written); err != nil {
			t.Fatal(err)
		}
	}

	store(t, statusInput(t, "recent", map[string]any{"effort": nil}), usageNow)
	if files := storedFiles(t); len(files) != 3 {
		t.Errorf("before another session: %v", files)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	store(t, statusInput(t, "next", nil), usageNow)
	files := strings.Join(storedFiles(t), " ")
	if strings.Count(files, ".json") != 2 || !strings.Contains(files, "recent") || !strings.Contains(files, "next") {
		t.Errorf("after another session: %v", files)
	}
}

// TestStatusLineCommand runs the user's command with the same input and passes on
// its output and its exit code, also if nothing can be stored.
func TestStatusLineCommand(t *testing.T) {
	useProfile(t)
	input := statusInput(t, "one", nil) + "\n\x00\xff"
	valid := statusInput(t, "one", nil)
	file := filepath.Join(t.TempDir(), "file")
	writeSessionFile(t, file, "")

	for name, test := range map[string]struct {
		state, input string
		command      []string
		code         int
		stdout       string
		stderr       []string
	}{
		"no command":            {input: valid},
		"no command, no state":  {state: file, input: valid, code: 1, stderr: []string{"reeve statusline:", "not a directory"}},
		"output and exit code":  {input: valid, command: []string{"sh", "-c", `cat; printf ' $x\033[0m'; echo "a  b" >&2; exit 3`}, code: 3, stdout: valid + " $x\x1b[0m", stderr: []string{"a  b\n"}},
		"arguments":             {input: valid, command: []string{"printf", "%s|", "a b", "-version"}, stdout: "a b|-version|"},
		"command reads nothing": {input: valid, command: []string{"echo", "line"}, stdout: "line\n"},
		"state not writable":    {state: file, input: valid, command: []string{"cat"}, stdout: valid, stderr: []string{"not a directory"}},
		"unknown input":         {input: input, command: []string{"cat"}, stdout: input, stderr: []string{"parse the input"}},
		"ended by a signal":     {input: valid, command: []string{"sh", "-c", "kill -TERM $$"}, code: 143},
		"missing command":       {input: valid, command: []string{"/missing/command"}, code: 127, stderr: []string{"/missing/command"}},
	} {
		t.Run(name, func(t *testing.T) {
			if test.state != "" {
				t.Setenv("XDG_STATE_HOME", test.state)
			}
			var stdout, stderr bytes.Buffer
			code := runStatusLine(test.command, strings.NewReader(test.input), &stdout, &stderr)
			if code != test.code || stdout.String() != test.stdout {
				t.Errorf("exit code %d, output %q", code, stdout.String())
			}
			for _, want := range test.stderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("no %q in %q", want, stderr.String())
				}
			}
			if len(test.stderr) == 0 && stderr.Len() > 0 {
				t.Errorf("unexpected error %q", stderr.String())
			}
		})
	}
}

// TestStatusLinesAtOnce stores complete files while other status lines write and
// delete files and pages read them.
func TestStatusLinesAtOnce(t *testing.T) {
	profile := useProfile(t)
	var wait sync.WaitGroup
	for i := range 40 {
		wait.Go(func() {
			session := fmt.Sprintf("session-%d", i%4)
			limits := reportedLimits(float64(i), time.Hour, float64(i), time.Hour)
			input := statusInput(t, session, map[string]any{"rate_limits": limits})
			if err := storeClaudeUsage([]byte(input), usageNow); err != nil {
				t.Error(err)
			}
			if usage, found, err := storedClaudeUsage(profile, session); err != nil || !found || usage.Model == "" {
				t.Errorf("read %+v, %t, %v", usage, found, err)
			}
			if _, _, err := claudeAccountLimits(profile, usageNow); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if files := storedFiles(t); len(files) != 4 {
		t.Errorf("files %v", files)
	}
}

// TestStateDirectory is the one of the environment, if that is valid.
func TestStateDirectory(t *testing.T) {
	t.Setenv("HOME", "/home/someone")
	for value, want := range map[string]string{
		"":         "/home/someone/.local/state/reeve",
		"relative": "/home/someone/.local/state/reeve",
		"/state":   "/state/reeve",
	} {
		t.Setenv("XDG_STATE_HOME", value)
		if got, err := stateDir(); err != nil || got != want {
			t.Errorf("%q: got %s, %v", value, got, err)
		}
	}
}

// TestClaudeTranscriptUsage takes the model, the effort and the tokens of the last
// answer of the main conversation if the status line stored nothing.
func TestClaudeTranscriptUsage(t *testing.T) {
	profile := useProfile(t)
	answer := func(model string, tokens int, changes map[string]any) string {
		fields := assistantBlocks("2026-11-04T05:01:00Z")
		fields["message"].(map[string]any)["model"] = model
		fields["message"].(map[string]any)["usage"] = map[string]any{
			"input_tokens":                2,
			"cache_creation_input_tokens": tokens,
			"cache_read_input_tokens":     1000,
			"output_tokens":               5000,
		}
		for name, value := range changes {
			fields[name] = value
		}
		return record(t, fields)
	}
	synthetic := assistantBlocks("2026-11-04T05:02:00Z")
	synthetic["message"].(map[string]any)["model"] = "<synthetic>"

	first := answer("example-1", 20000, map[string]any{"effort": "high"})
	for want, lines := range map[string][]string{
		"example-1/high/-/21002": {first, record(t, synthetic), answer("example-2", 7, map[string]any{"isSidechain": true})},
		"example-2//-/31002":     {first, answer("example-2", 30000, nil)},
		"example-1/high/-/0":     {first, `{"type":"system","subtype":"compact_boundary","content":"Conversation compacted"}`},
		"//-/0":                  {record(t, userText("hello", "2026-11-04T05:01:00Z"))},
	} {
		session := Session{ConfigDir: profile, SessionID: "one", Transcript: writeTranscript(t, lines...)}
		usage, reported, err := session.usage()
		if got := describe(usage); err != nil || reported || got != want {
			t.Errorf("got %s, want %s, %t, %v", got, want, reported, err)
		}
	}

	// A session that was resumed has no share before its first answer.
	session := Session{ConfigDir: profile, SessionID: "one", Transcript: writeTranscript(t, first)}
	store(t, statusInput(t, "one", map[string]any{"context_window": map[string]any{"used_percentage": nil}}), usageNow)
	usage, reported, err := session.usage()
	if got := describe(usage); err != nil || !reported || got != "Example 1/high/-/21002" {
		t.Errorf("without a share: got %s, %t, %v", got, reported, err)
	}

	file := filepath.Join(t.TempDir(), "file")
	writeSessionFile(t, file, "")
	t.Setenv("XDG_STATE_HOME", file)
	usage, _, err = session.usage()
	if got := describe(usage); err == nil || got != "example-1/high/-/21002" {
		t.Errorf("state not readable: got %s, %v", got, err)
	}
}
