package promptextract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	userQueryOpen  = "<user_query>"
	userQueryClose = "</user_query>"
	timestampOpen  = "<timestamp>"
	timestampClose = "</timestamp>"
)

// grok2PromptFromLine reads one Grok Build 2.x agent-host transcript line.
// Live 2.0.13 files are {"role":"user"|"assistant","message":{"content":[...]}}
// with no top-level type. A typed prompt is a user line whose text contains
// a <user_query> region, usually after a <timestamp> line. Assistant lines
// (including type "tool_use" blocks) and any role other than "user" are
// skipped. A user line with no <user_query> (for example a <user_info>
// prefix, which 2.0.13 stores in session.sqlite but not in the jsonl) is
// also skipped. Tool results were observed in session.sqlite as
// role "tool" with type "tool-result"; they did not appear in the jsonl,
// but that shape is skipped if it shows up.
func grok2PromptFromLine(lineNo int, fields map[string]json.RawMessage) (Prompt, bool, error) {
	role, ok := jsonStringOrSkip(fields["role"])
	if !ok || role != "user" {
		return Prompt{}, false, nil
	}
	raw, err := grokMessageContent(fields)
	if err != nil {
		return Prompt{}, false, err
	}
	text, err := grokTextFromContent(raw)
	if err != nil {
		return Prompt{}, false, err
	}
	query, ok := extractUserQuery(text)
	if !ok {
		return Prompt{}, false, nil
	}
	return grokUserPrompt(lineNo, query, text, fields)
}

// grok1PromptFromLine reads one Grok Build 1.x chat_history.jsonl user
// record: {"type":"user","content":[{"type":"text","text":"..."}],...}.
// Live 1.0.92 research (dev-docs/research/user-prompt-extraction.md)
// found that typed prompts have a prompt_index and are wrapped in
// <user_query>, and that type "user" lines with no prompt_index, or
// with synthetic_reason "system_reminder", are not typed prompts.
func grok1PromptFromLine(lineNo int, fields map[string]json.RawMessage) (Prompt, bool, error) {
	reason, err := optionalString(fields, "synthetic_reason")
	if err != nil {
		return Prompt{}, false, fmt.Errorf("malformed json: %w", err)
	}
	if reason != "" && reason != "human" {
		return Prompt{}, false, nil
	}
	hasIndex, err := hasJSONNumber(fields, "prompt_index")
	if err != nil {
		return Prompt{}, false, err
	}
	text, err := grokTextFromContent(fields["content"])
	if err != nil {
		return Prompt{}, false, err
	}
	if !hasIndex && !strings.Contains(text, userQueryOpen) {
		return Prompt{}, false, nil
	}
	query, ok := extractUserQuery(text)
	if !ok {
		if strings.Contains(text, userQueryOpen) {
			return Prompt{}, false, nil
		}
		// 1.x record with prompt_index but no <user_query> wrapper.
		query = text
	}
	return grokUserPrompt(lineNo, query, text, fields)
}

func grokUserPrompt(lineNo int, query, source string, fields map[string]json.RawMessage) (Prompt, bool, error) {
	query = strings.TrimSpace(stripHarness(query))
	if query == "" || isInterrupt(query) {
		return Prompt{}, false, nil
	}
	uuid, err := optionalString(fields, "uuid")
	if err != nil {
		return Prompt{}, false, fmt.Errorf("malformed json: %w", err)
	}
	sessionID, err := optionalString(fields, "sessionId")
	if err != nil {
		return Prompt{}, false, fmt.Errorf("malformed json: %w", err)
	}
	timestamp, err := optionalString(fields, "timestamp")
	if err != nil {
		return Prompt{}, false, fmt.Errorf("malformed json: %w", err)
	}
	if timestamp == "" {
		timestamp = extractTimestamp(source)
	}
	return Prompt{
		Line:      lineNo,
		UUID:      uuid,
		SessionID: sessionID,
		Timestamp: timestamp,
		Text:      query,
	}, true, nil
}

func grokMessageContent(fields map[string]json.RawMessage) (json.RawMessage, error) {
	if raw, ok := fields["message"]; ok {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			return nil, nil
		}
		if raw[0] != '{' {
			return nil, fmt.Errorf("message must be an object")
		}
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			return nil, fmt.Errorf("message: %w", err)
		}
		return msg["content"], nil
	}
	// session.sqlite on 2.0.13 stores the same messages with content at
	// the top level. Accept that shape if a caller feeds it to Extract.
	return fields["content"], nil
}

// grokTextFromContent joins type "text" blocks, and also a bare string.
// tool_use, tool-call, tool_result, tool-result, reasoning, and any other
// block type are dropped. That keeps tool input and tool output out of
// the prompt text even if they appear on a user line.
func grokTextFromContent(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", nil
	}
	switch raw[0] {
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", fmt.Errorf("message.content: %w", err)
		}
		return s, nil
	case '[':
		var blocks []json.RawMessage
		if err := json.Unmarshal(raw, &blocks); err != nil {
			return "", fmt.Errorf("message.content: %w", err)
		}
		var parts []string
		for _, block := range blocks {
			piece, keep, err := grokTextBlock(block)
			if err != nil {
				return "", err
			}
			if keep {
				parts = append(parts, piece)
			}
		}
		return strings.Join(parts, "\n"), nil
	default:
		return "", fmt.Errorf("message.content must be a string or an array of blocks")
	}
}

func grokTextBlock(raw json.RawMessage) (string, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", false, nil
	}
	if raw[0] != '{' {
		return "", false, fmt.Errorf("message.content block must be an object")
	}
	var block map[string]json.RawMessage
	if err := json.Unmarshal(raw, &block); err != nil {
		return "", false, fmt.Errorf("message.content: %w", err)
	}
	kind, ok := jsonStringOrSkip(block["type"])
	if !ok || kind != "text" {
		return "", false, nil
	}
	textRaw := bytes.TrimSpace(block["text"])
	if len(textRaw) == 0 || bytes.Equal(textRaw, []byte("null")) {
		return "", false, nil
	}
	var text string
	if err := json.Unmarshal(textRaw, &text); err != nil {
		return "", false, fmt.Errorf("text block's text must be a string")
	}
	return text, true, nil
}

// extractUserQuery returns the trimmed inner text of the first
// <user_query>...</user_query> region. The tags are Grok harness, not
// user-typed text, and are not on Claude's strip list. An unclosed
// opener keeps the rest of the string, so a person asking about the tag
// is not dropped. ok is false when there is no opener, or the captured
// text is empty.
func extractUserQuery(s string) (string, bool) {
	i := strings.Index(s, userQueryOpen)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(userQueryOpen):]
	if j := strings.Index(rest, userQueryClose); j >= 0 {
		rest = rest[:j]
	}
	out := strings.TrimSpace(rest)
	return out, out != ""
}

func extractTimestamp(s string) string {
	i := strings.Index(s, timestampOpen)
	if i < 0 {
		return ""
	}
	rest := s[i+len(timestampOpen):]
	j := strings.Index(rest, timestampClose)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:j])
}

func hasJSONNumber(fields map[string]json.RawMessage, key string) (bool, error) {
	raw, ok := fields[key]
	if !ok {
		return false, nil
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false, nil
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err != nil {
		return false, fmt.Errorf("%s must be a number", key)
	}
	return true, nil
}
