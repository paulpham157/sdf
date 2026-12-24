package record

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	promptCap    = 16 << 10
	responseCap  = 16 << 10
	reasoningCap = 16 << 10
	commandCap   = 2 << 10
	pathCap      = 2 << 10
	failOutCap   = 4 << 10
	errorCap     = 2 << 10
)

var pathKeys = []string{"file_path", "path", "filePath", "target_file", "notebook_path"}

var promptKeys = []string{"prompt", "user_prompt", "request_text"}

var responseKeys = []string{"response", "response_text", "completion"}

var commandKeys = []string{"full_command", "tool_input", "command", "bash_command"}

var failOutKeys = []string{"tool_output", "output", "stdout", "stderr", "error", "error.message", "result"}

var errorMessageKeys = []string{"error", "error.message", "error_message", "errorMessage", "exception.message"}

var secretToken = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`ghp_[A-Za-z0-9]+`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]+`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
}

// redactOne applies selective storage to one record.
func redactOne(rec Record) (Record, bool) {
	orig := rec
	s := &scrub{}
	attrs := copyMap(rec.Attributes)
	if attrs == nil {
		attrs = map[string]any{}
	}
	delete(attrs, ContentKept)

	commit := ""
	if _, has := attrs["sdf.git_commit_id"]; !has {
		commit = parameterCommit(rec.Attributes["tool_parameters"])
	}

	event := eventName(rec)
	decision := isToolDecision(event, rec)
	result := isToolResult(event, rec)
	failed := toolFailed(attrs)
	readLike := isReadLikeTool(attrs)

	path := extractPath(rec.Attributes)
	command := ""
	if result && !decision {
		command = extractCommand(rec.Attributes)
	}
	failOut := ""
	if result && failed && !readLike {
		failOut = firstText(rec.Attributes, failOutKeys)
	}

	saved := map[string]any{}
	save := func(keys []string) {
		for _, k := range keys {
			if v, ok := attrs[k]; ok {
				saved[k] = v
				delete(attrs, k)
			}
		}
	}
	save(promptKeys)
	save(responseKeys)
	save(pathKeys)
	save(errorMessageKeys)
	save([]string{"reasoning"})
	if result && !decision {
		if v, ok := attrs["full_command"]; ok {
			saved["full_command"] = v
			delete(attrs, "full_command")
		}
		if failOut != "" {
			if v, ok := attrs["tool_output"]; ok {
				saved["tool_output"] = v
				delete(attrs, "tool_output")
			}
		}
	}

	errs := rec.Signal == "logs" || rec.Signal == "traces"
	attrs = s.walk(attrs, "", errs, true)

	for _, k := range promptKeys {
		if v, ok := saved[k]; ok && textual(v) {
			attrs[k] = keepValue(v, promptCap)
		} else if ok {
			attrs[k] = v
		}
	}
	for _, k := range responseKeys {
		if v, ok := saved[k]; ok && textual(v) {
			attrs[k] = keepValue(v, responseCap)
		} else if ok {
			attrs[k] = v
		}
	}
	if v, ok := saved["reasoning"]; ok {
		if s, ok := v.(string); ok {
			attrs["reasoning"] = KeepReasoning(s)
		} else {
			attrs["reasoning"] = v
		}
	}
	for _, k := range pathKeys {
		if v, ok := saved[k]; ok {
			if s, ok := v.(string); ok {
				attrs[k] = keepPath(s)
			} else {
				attrs[k] = v
			}
		}
	}
	if path != "" {
		attrs["file_path"] = keepPath(path)
	}

	keepFailError := failOut != ""
	for _, k := range errorMessageKeys {
		v, ok := saved[k]
		if !ok {
			continue
		}
		if keepFailError && (k == "error" || k == "error.message") {
			// The failed call's output tail is stored once, on tool_output.
			if _, had := orig.Attributes[k]; had {
				s.drop(k, "error_bytes", v)
			}
			continue
		}
		if textual(v) {
			attrs[k] = keepValue(v, errorCap)
		} else {
			attrs[k] = v
		}
	}

	if command != "" {
		attrs["full_command"] = keepText(command, commandCap)
	} else if v, ok := saved["full_command"]; ok && result && !decision {
		if s, ok := v.(string); ok {
			attrs["full_command"] = keepText(s, commandCap)
		}
	}
	if failOut != "" {
		attrs["tool_output"] = keepTail(failOut, failOutCap)
	}

	if decision {
		for _, k := range []string{"tool_input", "tool_parameters", "full_command"} {
			if v, ok := attrs[k]; ok {
				dropAttr(s, attrs, k, v, k+"_bytes")
			}
		}
	}
	if command != "" {
		for _, k := range []string{"tool_input", "tool_parameters", "command", "bash_command"} {
			if v, ok := attrs[k]; ok {
				dropAttr(s, attrs, k, v, k+"_bytes")
			}
		}
	}

	resource := rec.Resource
	if rec.Resource != nil {
		resource = s.walk(rec.Resource, "resource", false, false)
	}

	body := rec.Body
	name := rec.Name
	if rec.Body != nil && *rec.Body != "" && !bodyIsName(rec) {
		droppedBody := *rec.Body
		s.drop("body", "body_bytes", droppedBody)
		body = nil
		if rec.Name != nil && *rec.Name == droppedBody {
			s.dropped = append(s.dropped, "name")
			name = nil
		}
	}
	status := rec.StatusMessage
	if rec.StatusMessage != nil && *rec.StatusMessage != "" {
		if rec.StatusCode == "ERROR" {
			kept := keepText(*rec.StatusMessage, errorCap)
			if kept != *rec.StatusMessage {
				status = &kept
			}
		} else {
			s.dropped = append(s.dropped, "status.message")
			status = nil
		}
	}

	if commit != "" {
		attrs["sdf.git_commit_id"] = commit
	}
	for k, n := range s.sizes {
		if prev, ok := attrs[k].(int64); ok {
			n += prev
		}
		attrs[k] = n
	}
	if len(s.dropped) > 0 {
		seen := map[string]bool{}
		if prev, ok := rec.Attributes["sdf.redacted"].(string); ok && prev != "" {
			for _, k := range strings.Split(prev, ",") {
				seen[k] = true
			}
		}
		for _, k := range s.dropped {
			seen[k] = true
		}
		list := make([]string, 0, len(seen))
		for k := range seen {
			list = append(list, k)
		}
		sort.Strings(list)
		attrs["sdf.redacted"] = strings.Join(list, ",")
	}

	rec.Attributes = attrs
	rec.Resource = resource
	rec.Body = body
	rec.Name = name
	rec.StatusMessage = status
	if recordSame(rec, orig) {
		return orig, false
	}
	return rec, true
}

func dropAttr(s *scrub, attrs map[string]any, key string, v any, sizeKey string) {
	if _, ok := attrs[key]; !ok {
		return
	}
	delete(attrs, key)
	s.drop(key, sizeKey, v)
}

func keepText(s string, cap int) string {
	s = redactSecrets(s)
	if cap > 0 && len(s) > cap {
		s = s[:cap]
	}
	return s
}

func keepPath(path string) string {
	return capUTF8(redactSecrets(rewriteHome(path)), pathCap)
}

func capUTF8(s string, cap int) string {
	if cap <= 0 || len(s) <= cap {
		return s
	}
	for cap > 0 && !utf8.RuneStart(s[cap]) {
		cap--
	}
	return s[:cap]
}

// KeepReasoning caps one reasoning block at 16 KB and replaces a
// secret-shaped token with <REDACTED>. The secret check runs before the
// cap, so a token at the start cannot survive a cut. The cut walks back
// to a UTF-8 boundary, so a multi-byte character on the cap never leaves
// more than 16 KB or a replacement character.
func KeepReasoning(s string) string {
	return capUTF8(redactSecrets(s), reasoningCap)
}

func keepTail(s string, cap int) string {
	s = redactSecrets(s)
	if cap > 0 && len(s) > cap {
		s = s[len(s)-cap:]
	}
	return s
}

func keepValue(v any, cap int) any {
	if s, ok := v.(string); ok {
		return keepText(s, cap)
	}
	return v
}

func redactSecrets(s string) string {
	for _, re := range secretToken {
		s = re.ReplaceAllString(s, "<REDACTED>")
	}
	return s
}

func copyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m)+4)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func mapsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || stringifyAttr(v) != stringifyAttr(bv) {
			return false
		}
	}
	return true
}

func stringifyAttr(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func ptrEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func recordSame(a, b Record) bool {
	return ptrEq(a.Name, b.Name) && ptrEq(a.Body, b.Body) && ptrEq(a.StatusMessage, b.StatusMessage) &&
		mapsEqual(a.Attributes, b.Attributes) && mapsEqual(a.Resource, b.Resource)
}

func eventName(rec Record) string {
	if s, ok := rec.Attributes["event.name"].(string); ok && s != "" {
		return s
	}
	if rec.Name != nil {
		return *rec.Name
	}
	return ""
}

func isToolDecision(event string, rec Record) bool {
	e := strings.ToLower(event)
	if strings.Contains(e, "tool_decision") {
		return true
	}
	if rec.Name != nil && strings.Contains(strings.ToLower(*rec.Name), "tool_decision") {
		return true
	}
	return false
}

func isToolResult(event string, rec Record) bool {
	e := strings.ToLower(event)
	if strings.Contains(e, "tool_result") || strings.Contains(e, "tool_call") {
		return true
	}
	if rec.Name != nil {
		n := strings.ToLower(*rec.Name)
		if strings.Contains(n, "tool_result") || strings.Contains(n, "tool_call") {
			return true
		}
	}
	_, hasTool := rec.Attributes["tool_name"]
	_, hasUse := rec.Attributes["tool_use_id"]
	return hasTool && hasUse && !isToolDecision(event, rec)
}

func toolFailed(attrs map[string]any) bool {
	switch v := attrs["success"].(type) {
	case bool:
		if !v {
			return true
		}
	case string:
		if v == "false" || v == "0" {
			return true
		}
	}
	if s, ok := attrs["outcome"].(string); ok {
		switch strings.ToLower(s) {
		case "error", "failure", "failed", "fail":
			return true
		}
	}
	if n, ok := intOf(attrs["exit_code"]); ok && n != 0 {
		return true
	}
	return false
}

func isReadLikeTool(attrs map[string]any) bool {
	name, _ := attrs["tool_name"].(string)
	n := strings.ToLower(name)
	switch n {
	case "read_file", "read", "grep", "glob", "list_dir", "listdir", "list", "search", "find", "web_search":
		return true
	}
	return strings.HasPrefix(n, "read_") || strings.HasPrefix(n, "list_")
}

func extractPath(attrs map[string]any) string {
	if attrs == nil {
		return ""
	}
	for _, k := range pathKeys {
		if s, ok := attrs[k].(string); ok && s != "" {
			return s
		}
	}
	for _, k := range []string{"tool_parameters", "tool_input", "arguments", "function_args"} {
		if p := pathFromValue(attrs[k]); p != "" {
			return p
		}
	}
	return ""
}

func pathFromValue(v any) string {
	m := asMap(v)
	if m == nil {
		return ""
	}
	for _, k := range pathKeys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func extractCommand(attrs map[string]any) string {
	if attrs == nil {
		return ""
	}
	for _, k := range commandKeys {
		if s, ok := attrs[k].(string); ok && s != "" && !looksJSONObject(s) {
			return s
		}
	}
	for _, k := range []string{"tool_parameters", "tool_input", "arguments", "function_args"} {
		if m := asMap(attrs[k]); m != nil {
			for _, ck := range []string{"bash_command", "command", "cmd", "full_command"} {
				if s, ok := m[ck].(string); ok && s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func firstText(attrs map[string]any, keys []string) string {
	for _, k := range keys {
		if s, ok := attrs[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func asMap(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case string:
		raw := strings.TrimSpace(t)
		if !looksJSONObject(raw) {
			return nil
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) != nil {
			return nil
		}
		return m
	}
	return nil
}

func looksJSONObject(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "{")
}

func rewriteHome(path string) string {
	home := os.Getenv("HOME")
	if home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+"/") {
		return "~" + path[len(home):]
	}
	return path
}
