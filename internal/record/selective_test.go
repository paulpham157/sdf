package record

import (
	"strings"
	"testing"
)

const (
	selectivePrompt   = "Read notes.txt, edit main.go, then run the two shell commands."
	selectiveResponse = "Read notes.txt, edited main.go, and the second command failed."
	selectiveReadOut  = "READ_FILE_OUTPUT_MARKER notes.txt body that sdf must not keep"
	selectiveEditOld  = "OLD_STRING_PAYLOAD_MARKER"
	selectiveEditNew  = "NEW_STRING_PAYLOAD_MARKER"
	selectivePassCmd  = "echo SELECTIVE_PASS_CMD"
	selectiveFailCmd  = "echo SELECTIVE_FAIL_CMD; exit 7"
	selectiveFailHead = "FAIL_OUTPUT_HEAD_MARKER"
	selectiveFailTail = "FAIL_OUTPUT_TAIL_MARKER"
	selectivePassOut  = "PASS_OUTPUT_MARKER must not be stored"
	selectivePassID   = "call-pass-1"
	selectiveFailID   = "call-fail-1"
	selectiveReadID   = "call-read-1"
	selectiveEditID   = "call-edit-1"
	selectiveSHA      = "0123456789abcdef0123456789abcdef01234567"
)

func grokLog(name, session string, attrs map[string]any) Record {
	all := map[string]any{"session.id": session, "event.name": name}
	for k, v := range attrs {
		all[k] = v
	}
	return Record{
		Signal:      "logs",
		ServiceName: Str("grok-cli"),
		SessionID:   Str(session),
		Name:        Str(name),
		Body:        Str(name),
		Attributes:  all,
		Resource:    map[string]any{"service.name": "grok-cli"},
	}
}

func attrString(rec Record, key string) string {
	s, _ := rec.Attributes[key].(string)
	return s
}

func blobOf(recs []Record) string {
	var b strings.Builder
	for _, rec := range recs {
		if rec.Name != nil {
			b.WriteString(*rec.Name)
			b.WriteByte('\n')
		}
		if rec.Body != nil {
			b.WriteString(*rec.Body)
			b.WriteByte('\n')
		}
		for k, v := range rec.Attributes {
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(stringify(v))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		parts := make([]string, len(t))
		for i, x := range t {
			parts[i] = stringify(x)
		}
		return strings.Join(parts, ",")
	case map[string]any:
		var b strings.Builder
		for k, x := range t {
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(stringify(x))
			b.WriteByte(';')
		}
		return b.String()
	default:
		return ""
	}
}

func grokSessionRecords(session, home string) []Record {
	failOut := selectiveFailHead + strings.Repeat("x", 5000) + selectiveFailTail
	editPath := home + "/src/main.go"
	return []Record{
		grokLog("grok_code.user_prompt", session, map[string]any{
			"prompt": selectivePrompt, "user_prompt": selectivePrompt, "model": "grok-4.7",
		}),
		grokLog("grok_code.tool_decision", session, map[string]any{
			"tool_name": "read_file", "tool_use_id": selectiveReadID, "decision": "allow",
			"tool_input":      `{"file_path":"` + home + `/notes.txt"}`,
			"tool_parameters": `{"file_path":"` + home + `/notes.txt"}`,
		}),
		grokLog("grok_code.tool_result", session, map[string]any{
			"tool_name": "read_file", "tool_use_id": selectiveReadID, "success": true, "outcome": "success",
			"tool_input":      `{"file_path":"` + home + `/notes.txt"}`,
			"tool_parameters": map[string]any{"file_path": home + "/notes.txt"},
			"tool_output":     selectiveReadOut,
		}),
		grokLog("grok_code.tool_decision", session, map[string]any{
			"tool_name": "search_replace", "tool_use_id": selectiveEditID, "decision": "allow",
			"full_command": selectiveEditOld,
		}),
		grokLog("grok_code.tool_result", session, map[string]any{
			"tool_name": "search_replace", "tool_use_id": selectiveEditID, "success": true, "outcome": "success",
			"tool_parameters": map[string]any{
				"file_path": editPath, "old_string": selectiveEditOld, "new_string": selectiveEditNew, "content": selectiveEditNew,
			},
			"tool_output": "wrote " + editPath,
		}),
		grokLog("grok_code.tool_decision", session, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": selectivePassID, "decision": "allow",
			"tool_input": selectivePassCmd, "tool_parameters": selectivePassCmd, "full_command": selectivePassCmd,
		}),
		grokLog("grok_code.tool_result", session, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": selectivePassID, "success": true, "outcome": "success",
			"tool_input": selectivePassCmd, "tool_parameters": selectivePassCmd, "full_command": selectivePassCmd,
			"tool_output": selectivePassOut,
		}),
		grokLog("grok_code.tool_decision", session, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": selectiveFailID, "decision": "allow",
			"tool_input": selectiveFailCmd, "tool_parameters": selectiveFailCmd, "full_command": selectiveFailCmd,
		}),
		grokLog("grok_code.tool_result", session, map[string]any{
			"tool_name": "run_terminal_command", "tool_use_id": selectiveFailID, "success": false, "outcome": "error",
			"exit_code":  int64(7),
			"tool_input": selectiveFailCmd, "tool_parameters": selectiveFailCmd, "full_command": selectiveFailCmd,
			"tool_output": failOut, "error": failOut,
		}),
		grokLog("grok_code.assistant_response", session, map[string]any{
			"response": selectiveResponse, "response_text": selectiveResponse,
		}),
	}
}

func TestSelectiveRedactKeepsGrokSessionSignals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	in := grokSessionRecords("sess-selective-1", home)
	out := Redact(in)
	blob := blobOf(out)

	if !strings.Contains(blob, selectivePrompt) {
		t.Fatalf("selective storage dropped the task prompt")
	}
	if !strings.Contains(blob, selectiveResponse) {
		t.Fatalf("selective storage dropped the final response text")
	}
	if strings.Contains(blob, selectiveReadOut) {
		t.Fatalf("selective storage kept read_file output")
	}
	if !strings.Contains(blob, "~/src/main.go") && !strings.Contains(blob, home+"/src/main.go") {
		t.Fatalf("selective storage dropped the edited path")
	}
	if strings.Contains(blob, selectiveEditOld) || strings.Contains(blob, selectiveEditNew) {
		t.Fatalf("selective storage kept the edit payload")
	}
	if !strings.Contains(blob, selectivePassCmd) {
		t.Fatalf("selective storage dropped the passing shell command")
	}
	if strings.Contains(blob, selectivePassOut) {
		t.Fatalf("selective storage kept a successful command's output")
	}
	if !strings.Contains(blob, selectiveFailCmd) {
		t.Fatalf("selective storage dropped the failing shell command")
	}
	if !strings.Contains(blob, selectiveFailTail) {
		t.Fatalf("selective storage dropped the failing command output tail")
	}
	if strings.Contains(blob, selectiveFailHead) {
		t.Fatalf("selective storage kept more than the failing output tail")
	}
	if strings.Contains(blob, ContentKept) || strings.Contains(blob, "sdf.content=kept") {
		t.Fatalf("selective storage wrote sdf.content=kept")
	}
}

func TestSelectiveRedactKeepsEachShellCommandOncePerToolUseID(t *testing.T) {
	home := t.TempDir()
	out := Redact(grokSessionRecords("sess-selective-2", home))
	blob := blobOf(out)
	if n := strings.Count(blob, selectivePassCmd); n != 1 {
		t.Fatalf("passing command stored %d times, want once per tool_use_id", n)
	}
	if n := strings.Count(blob, selectiveFailCmd); n != 1 {
		t.Fatalf("failing command stored %d times, want once per tool_use_id", n)
	}
	for _, rec := range out {
		if attrString(rec, "event.name") != "grok_code.tool_decision" {
			continue
		}
		for _, key := range []string{"tool_input", "tool_parameters", "full_command"} {
			if _, ok := rec.Attributes[key]; ok {
				t.Fatalf("tool_decision kept %s", key)
			}
		}
	}
}

func TestSelectiveRedactStoresSecretShapedPromptAsRedacted(t *testing.T) {
	secret := "s" + "k-" + "SelectiveFakeToken0123456789abcd"
	prompt := "use this key " + secret + " please"
	out := Redact([]Record{grokLog("grok_code.user_prompt", "sess-secret", map[string]any{
		"prompt": prompt, "user_prompt": prompt,
	})})
	blob := blobOf(out)
	if strings.Contains(blob, secret) {
		t.Fatalf("secret-shaped token was stored in the kept prompt")
	}
	if !strings.Contains(blob, "<REDACTED>") {
		t.Fatalf("kept prompt did not store the secret-shaped token as <REDACTED>")
	}
}

func TestSelectiveRedactCopiesGitCommitIDBeforeDroppingToolParameters(t *testing.T) {
	out := Redact([]Record{{
		Signal: "logs", Name: Str("claude_code.tool_result"),
		Attributes: map[string]any{
			"event.name": "tool_result", "tool_name": "Bash",
			"tool_parameters": `{"bash_command":"git commit -m selective","git_commit_id":"` + selectiveSHA + `"}`,
		},
	}})[0]
	if out.Attributes["sdf.git_commit_id"] != selectiveSHA {
		t.Fatalf("sdf.git_commit_id = %v, want %s", out.Attributes["sdf.git_commit_id"], selectiveSHA)
	}
	if _, ok := out.Attributes["tool_parameters"]; ok {
		t.Fatal("tool_parameters stayed after selective storage")
	}
}

func TestSelectiveRedactKeepsHookCommitRevision(t *testing.T) {
	out := Redact([]Record{{
		Signal: "logs", Name: Str("sdf.git.commit"), Body: Str("sdf.git.commit"),
		Attributes: map[string]any{
			"event.name": "sdf.git.commit", "vcs.ref.head.revision": selectiveSHA,
		},
	}})[0]
	if out.Attributes["vcs.ref.head.revision"] != selectiveSHA {
		t.Fatalf("hook revision = %v", out.Attributes["vcs.ref.head.revision"])
	}
}
