package main

import "bytes"

// claudeTokens is the usage that a transcript has for each answer.
type claudeTokens struct {
	Input        int `json:"input_tokens"`
	CacheWritten int `json:"cache_creation_input_tokens"`
	CacheRead    int `json:"cache_read_input_tokens"`
}

// claudeTranscriptUsage reads the model, the effort and the tokens of the last
// answer. The transcript doesn't say at which size the context is compacted, nor
// how large it is after that until the next answer.
func claudeTranscriptUsage(path string) (contextUsage, error) {
	var usage contextUsage
	var compacted bool
	err := scanTranscriptTail(path, wholeFile, func(line []byte) bool {
		if !bytes.Contains(line, []byte(`"assistant"`)) && !bytes.Contains(line, []byte(`"compact_boundary"`)) {
			return false
		}
		record, ok := parseRecord(line)
		if !ok || record.IsSidechain {
			return false
		}
		if record.Type == "system" && record.Subtype == "compact_boundary" {
			compacted = true
			return false
		}
		tokens := record.Message.Usage
		total := tokens.Input + tokens.CacheWritten + tokens.CacheRead
		// Claude Code writes its own messages, such as errors, without tokens.
		if record.Type != "assistant" || total == 0 {
			return false
		}
		usage = contextUsage{Model: record.Message.Model, Effort: record.Effort}
		if !compacted {
			usage.Tokens = total
		}
		return true
	})
	return usage, err
}
