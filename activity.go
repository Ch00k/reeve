package main

import (
	"cmp"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
)

// toolBlock is the part of a tool call or its result in a transcript of Claude Code
// that tells what it does.
type toolBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
}

// activity says in a few words what the agent of a session does, or "" if it does
// nothing by itself. isKnown is not set if nothing told whether it works.
func (s Session) activity() (text string, isKnown bool) {
	switch s.Status {
	case "idle", "waiting":
		return "", true
	case "busy":
		// The transcripts of Codex have code in place of a description. One that can't be
		// read is an error of the conversation.
		if s.Codex || s.Transcript == "" {
			return "Working", true
		}
		tool, _ := runningTool(s.Transcript)
		return cmp.Or(withoutDirections(tool.describe()), "Working"), true
	}
	return "May be working", false
}

// runningTool returns the first tool call of Claude's last message that has no result
// yet, as Claude Code runs them in this order. It is empty if there is none.
func runningTool(path string) (toolBlock, error) {
	var running toolBlock
	var finished []string
	var last *string
	err := scanTranscriptTail(path, wholeFile, func(line []byte) bool {
		record, ok := parseRecord(line)
		if !ok || record.IsSidechain {
			return false
		}
		// A turn starts with a text, such as a prompt or a command, and an interrupt ends
		// it. While a tool runs, Claude Code adds only records that are marked as its own.
		if record.Type == "user" && !record.IsMeta && contentText(record.Message.Content) != "" {
			return true
		}
		if record.Type == "assistant" {
			// Claude Code writes a message in several records.
			if last != nil && *last != record.Message.ID {
				return true
			}
			last = &record.Message.ID
		}

		var blocks []toolBlock
		if json.Unmarshal(record.Message.Content, &blocks) != nil {
			return false
		}
		for _, block := range slices.Backward(blocks) {
			switch {
			case block.Type == "tool_result":
				finished = append(finished, block.ToolUseID)
			case block.Type == "tool_use" && !slices.Contains(finished, block.ID):
				running = block
			}
		}
		return false
	})
	return running, err
}

// describe says what a tool call does, or "" if the tool is not known.
func (b toolBlock) describe() string {
	var input struct {
		Description  string `json:"description"`
		Command      string `json:"command"`
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	if json.Unmarshal(b.Input, &input) != nil {
		return ""
	}

	switch b.Name {
	case "Bash", "Agent":
		command, _, _ := strings.Cut(strings.TrimSpace(input.Command), "\n")
		return cmp.Or(strings.TrimSpace(input.Description), command)
	case "Read", "Edit", "Write", "NotebookEdit":
		path := cmp.Or(input.FilePath, input.NotebookPath)
		if path == "" {
			return ""
		}
		if b.Name == "Read" {
			return "Reading " + filepath.Base(path)
		}
		return "Editing " + filepath.Base(path)
	}
	return ""
}
