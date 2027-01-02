package main

import (
	"strings"
	"testing"
)

// TestActivity says what Claude does by the first tool call of its last message that has
// no result. Without one that is known, it says only that the agent works, and nothing
// if the agent doesn't.
func TestActivity(t *testing.T) {
	const at = "2026-11-04T05:01:00Z"
	call := func(message, id, name string, input map[string]any) string {
		fields := assistantBlocks(at, map[string]any{"type": "tool_use", "id": id, "name": name, "input": input})
		fields["message"].(map[string]any)["id"] = message
		return record(t, fields)
	}
	result := func(id string) string {
		fields := userText("", at)
		fields["message"].(map[string]any)["content"] = []map[string]any{
			{"type": "tool_result", "tool_use_id": id, "content": "ok"},
		}
		return record(t, fields)
	}
	sidechain := userText("Look around", at)
	sidechain["isSidechain"] = true
	meta := userText("Loaded", at)
	meta["isMeta"] = true

	test := map[string]any{"command": "make test", "description": "Run tests"}
	read := map[string]any{"file_path": "/src/parts.go"}
	prompt := record(t, userText("Sort the parts", at))
	for title, test := range map[string]struct {
		status string
		lines  []string
		want   string
	}{
		"a description":         {"busy", []string{prompt, call("m1", "1", "Bash", test)}, "Run tests"},
		"a command line":        {"busy", []string{call("m1", "1", "Bash", map[string]any{"command": "\ncd src\nmake"})}, "cd src"},
		"a subagent":            {"busy", []string{call("m1", "1", "Agent", map[string]any{"description": "Find parts"})}, "Find parts"},
		"a read file":           {"busy", []string{call("m1", "1", "Read", read)}, "Reading parts.go"},
		"an edited file":        {"busy", []string{call("m1", "1", "Edit", read)}, "Editing parts.go"},
		"a written file":        {"busy", []string{call("m1", "1", "Write", read)}, "Editing parts.go"},
		"a notebook":            {"busy", []string{call("m1", "1", "NotebookEdit", map[string]any{"notebook_path": "a/b.ipynb"})}, "Editing b.ipynb"},
		"a file without path":   {"busy", []string{call("m1", "1", "Read", nil)}, "Working"},
		"input of another type": {"busy", []string{call("m1", "1", "Bash", map[string]any{"command": 1})}, "Working"},
		"another tool":          {"busy", []string{call("m1", "1", "mcp__issues__create", test)}, "Working"},
		"a finished tool":       {"busy", []string{call("m1", "1", "Bash", test), result("1")}, "Working"},
		"the first of two":      {"busy", []string{call("m1", "1", "Bash", test), call("m1", "2", "Read", read)}, "Run tests"},
		"the second of two": {
			"busy", []string{call("m1", "1", "Bash", test), call("m1", "2", "Read", read), result("1")}, "Reading parts.go",
		},
		"an earlier message": {
			"busy", []string{call("m1", "1", "Bash", test), call("m2", "2", "Read", read), result("2")}, "Working",
		},
		"a tool before a prompt": {"busy", []string{call("m1", "1", "Bash", test), prompt}, "Working"},
		"a tool before a command": {
			"busy", []string{call("m1", "1", "Bash", test), record(t, userText("<command-name>/compact</command-name>", at))}, "Working",
		},
		"an interrupted tool": {
			"busy", []string{call("m1", "1", "Bash", test), record(t, userText(interruptNotices[0], at))}, "Working",
		},
		"a record of Claude Code": {"busy", []string{call("m1", "1", "Bash", test), record(t, meta)}, "Run tests"},
		"directions in a command line": {
			"busy", []string{call("m1", "1", "Bash", map[string]any{"command": "rm \u202eparts\u2069"})}, "rm parts",
		},
		"a subagent's record":  {"busy", []string{call("m1", "1", "Bash", test), record(t, sidechain)}, "Run tests"},
		"an idle agent":        {"idle", []string{call("m1", "1", "Bash", test)}, ""},
		"a background command": {"shell", []string{call("m1", "1", "Bash", test)}, ""},
		"a waiting agent":      {"waiting", []string{call("m1", "1", "Bash", test)}, ""},
		"an unknown state":     {"unknown", []string{call("m1", "1", "Bash", test)}, "May be working"},
	} {
		t.Run(title, func(t *testing.T) {
			session := Session{Status: test.status, Transcript: writeTranscript(t, test.lines...)}
			want := agentActivity{test.want, test.status != "unknown", strings.HasSuffix(title, "command line")}
			if got := session.activity(); got != want {
				t.Errorf("activity %+v, want %+v", got, want)
			}
		})
	}

	for title, session := range map[string]Session{
		"Codex":                {Status: "busy", Codex: true, Transcript: writeTranscript(t, call("m1", "1", "Bash", test))},
		"no transcript":        {Status: "busy"},
		"a missing transcript": {Status: "busy", Transcript: t.TempDir() + "/none.jsonl"},
	} {
		if got := session.activity(); got != (agentActivity{Text: "Working", IsKnown: true}) {
			t.Errorf("%s: activity %+v", title, got)
		}
	}
}
