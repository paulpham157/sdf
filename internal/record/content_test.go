package record

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestIsContentKey(t *testing.T) {
	for _, key := range []string{
		"prompt", "Prompt", "request_text", "response_text", "tool_input", "TOOL_INPUT", "tool_output",
		"tool_parameters", "full_command", "arguments", "result", "response", "completion", "messages",
		"content", "input", "output", "function_args", "gen_ai.prompt", "gen_ai.completion",
		"gen_ai.prompt.0.content", "gen_ai.completion.1.role", "gen_ai.input.messages",
		"gen_ai.input.messages.0.content", "Gen_AI.Input.Messages", "GEN_AI.OUTPUT.MESSAGES",
		"gen_ai.system_instructions", "gen_ai.tool.call.arguments", "gen_ai.tool.call.result",
		"gen_ai.tool.definitions", "gen_ai.input.messages_ref", "llm.input_messages",
		"llm.output_messages.0.message.content", "llm.prompts", "input.value", "output.value",
		// Under the gen_ai.prompt prefix, so dropped too.
		"gen_ai.prompt.name",
	} {
		if !IsContentKey(key) {
			t.Errorf("%s is content", key)
		}
	}
	for _, key := range []string{
		"input_tokens", "output_tokens", "gen_ai.usage.input_tokens", "gen_ai.usage.prompt_tokens",
		"gen_ai.prompt_tokens", "prompt_id", "prompt_length", "tool_name",
		"gen_ai.tool.name", "gen_ai.tool.call.id", "gen_ai.request.model", "gen_ai.input.messages_count",
		"error.type", "session.id", "event.name", "model", "type", "messages_count", "input.mime_type",
	} {
		if IsContentKey(key) {
			t.Errorf("%s is not content", key)
		}
	}
}

// TestIsContentKeyMatchesPrefixScan compares the segment tree with the
// previous linear scan, including mixed case and keys that share a prefix
// up to a character that is not a dot.
func TestIsContentKeyMatchesPrefixScan(t *testing.T) {
	keys := []string{
		"prompt", "Prompt", "PROMPT", "ai", "AI", "Ai.prompt", "aim", "air",
		"ai.prompt", "ai.usage.promptTokens", "gen_ai.prompt", "gen_ai.prompt.0.content",
		"gen_ai.prompt_tokens", "gen_ai.prompts", "Gen_AI.Input.Messages",
		"GEN_AI.OUTPUT.MESSAGES", "gen_ai.input.messages_ref", "gen_ai.input.messages_count",
		"input", "input.value", "input.value.extra", "input.mime_type", "tool.input",
		"tool.input.x", "tool.inputs", "tool.output", "session.id", "", "ai.", ".ai",
		"gen_ai.tool.call.arguments", "gen_ai.tool.call.arguments.0", "gen_ai.tool.call.id",
		"llm.prompts.0", "İnput",
	}
	for _, key := range keys {
		if got, want := IsContentKey(key), contentKeySlow(key); got != want {
			t.Errorf("IsContentKey(%q) = %v, slow scan %v", key, got, want)
		}
	}
}

// TestIsContentKeyRandomMatchesPrefixScan draws keys, including mixed case
// and Unicode, and checks IsContentKey against the old
// k == p || strings.HasPrefix(k, p+".") scan. The seed is fixed so a
// mismatch names the same key next time.
func TestIsContentKeyRandomMatchesPrefixScan(t *testing.T) {
	const seed = 276
	rng := rand.New(rand.NewSource(seed))
	forced := []string{
		"PROMPT", "PrOmPt", "İnput", "ıNPUT", "gen_ai.PROMPT.0.Content",
		"GEN_AI.TOOL.CALL.ARGUMENTS", "AI.prompt", "Ａi.prompt", "prompt字",
		"字", "Σ", "σ", "ς", "ñ", "Ñ", "é", "🔑", "gen_ai.prompt_tokens",
		"tool.input.x", "tool.inputs", "", "ai.", ".ai", "İ.prompt",
	}
	check := func(key string) {
		t.Helper()
		if !utf8.ValidString(key) {
			t.Fatalf("seed %d produced an invalid UTF-8 key %q", seed, key)
		}
		if got, want := IsContentKey(key), contentKeySlow(key); got != want {
			t.Fatalf("seed %d key %q IsContentKey=%v scan=%v", seed, key, got, want)
		}
	}
	for _, key := range forced {
		check(key)
	}
	for i := 0; i < 2000; i++ {
		check(randomContentKey(rng))
	}
}

func randomContentKey(rng *rand.Rand) string {
	switch rng.Intn(5) {
	case 0:
		return flipCase(rng, contentPrefixes[rng.Intn(len(contentPrefixes))])
	case 1:
		base := contentPrefixes[rng.Intn(len(contentPrefixes))]
		return flipCase(rng, base) + "." + randomRunes(rng, 1+rng.Intn(8))
	case 2:
		base := contentPrefixes[rng.Intn(len(contentPrefixes))]
		return flipCase(rng, base) + "_" + randomRunes(rng, 1+rng.Intn(6))
	case 3:
		keys := make([]string, 0, len(contentKeys))
		for k := range contentKeys {
			keys = append(keys, k)
		}
		return flipCase(rng, keys[rng.Intn(len(keys))])
	default:
		return randomRunes(rng, rng.Intn(24))
	}
}

// contentKeyRunes mixes ASCII, mixed-case letters, and Unicode that
// strings.ToLower treats specially (dotted I, final sigma, fullwidth).
var contentKeyRunes = []rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-İıñÑéΣσς字Ａ🔑")

func randomRunes(rng *rand.Rand, n int) string {
	b := make([]rune, n)
	for i := range b {
		b[i] = contentKeyRunes[rng.Intn(len(contentKeyRunes))]
	}
	return string(b)
}

func flipCase(rng *rand.Rand, s string) string {
	b := []rune(s)
	for i, r := range b {
		switch rng.Intn(3) {
		case 0:
			b[i] = r
		default:
			if r >= 'a' && r <= 'z' {
				b[i] = r - 'a' + 'A'
			} else if r >= 'A' && r <= 'Z' {
				b[i] = r - 'A' + 'a'
			}
		}
	}
	return string(b)
}

func contentKeySlow(key string) bool {
	k := strings.ToLower(key)
	if contentKeys[k] {
		return true
	}
	for _, p := range contentPrefixes {
		if k == p || strings.HasPrefix(k, p+".") {
			return true
		}
	}
	return false
}

func TestRedactNestedResourceBodyAndNumbers(t *testing.T) {
	in := []Record{{
		Signal: "logs", Name: Str("qwen-code.api_request"), Body: Str("Request text: secret prompt"),
		Attributes: map[string]any{
			"event.name": "qwen-code.api_request",
			"input":      int64(1200),
			"messages":   int64(3),
			"gen_ai":     map[string]any{"input": map[string]any{"messages": "secret nested"}, "model": "m"},
			"meta":       map[string]any{"Prompt": "secret meta", "count": int64(2)},
		},
		Resource: map[string]any{"service.name": "qwen-code", "gen_ai.system_instructions": "secret resource"},
	}}
	out := Redact(in)
	r := out[0]
	if r.Body != nil || r.Attributes["body_bytes"] != int64(27) {
		t.Fatalf("body %v %v", r.Body, r.Attributes["body_bytes"])
	}
	if r.Attributes["input"] != int64(1200) || r.Attributes["messages"] != int64(3) {
		t.Fatalf("numbers under content keys must stay: %v", r.Attributes)
	}
	g := r.Attributes["gen_ai"].(map[string]any)
	// gen_ai.input is itself a content key (input) holding text, so it goes whole.
	if g["model"] != "m" || g["input"] != nil {
		t.Fatalf("nested %v", g)
	}
	if m := r.Attributes["meta"].(map[string]any); m["Prompt"] != nil || m["count"] != int64(2) {
		t.Fatalf("meta %v", m)
	}
	if r.Resource["gen_ai.system_instructions"] != nil || r.Resource["service.name"] != "qwen-code" {
		t.Fatalf("resource %v", r.Resource)
	}
	if got := r.Attributes["sdf.redacted"]; got != "body,gen_ai.input,meta.Prompt,resource.gen_ai.system_instructions" {
		t.Fatalf("sdf.redacted %v", got)
	}
	if in[0].Body == nil || in[0].Resource["gen_ai.system_instructions"] == nil || in[0].Attributes["gen_ai"].(map[string]any)["input"].(map[string]any)["messages"] == nil {
		t.Fatal("caller's record changed")
	}
	again := Redact(out)
	if &again[0] != &out[0] {
		t.Fatalf("second pass changed the record: %v", again[0].Attributes)
	}
}

func TestRedactKeepsEventNameBodies(t *testing.T) {
	for _, body := range []string{"claude_code.api_request", "codex.sse_event"} {
		rec := Record{Signal: "logs", Name: Str("custom.event"), Body: Str(body), Attributes: map[string]any{}}
		out := Redact([]Record{rec})[0]
		if deref(out.Body) != body {
			t.Errorf("body %q dropped", body)
		}
	}
	for _, body := range []string{"custom.event"} {
		rec := Record{Signal: "logs", Name: Str("custom.event"), Body: Str(body), Attributes: map[string]any{"event.name": "custom.event"}}
		out := Redact([]Record{rec})[0]
		if deref(out.Body) != body {
			t.Errorf("body %q dropped", body)
		}
	}
	rec := Record{Signal: "logs", Name: Str("other"), Body: Str("SDF-LEAK-x"), Attributes: map[string]any{}}
	if out := Redact([]Record{rec})[0]; out.Body != nil {
		t.Fatal("a body that is not the event name must go, even without spaces")
	}
}

func TestRedactCopiesTheCommitOutOfToolParameters(t *testing.T) {
	sha := "0123456789abcdef0123456789abcdef01234567"
	for _, params := range []any{
		`{"bash_command":"git commit -m secret","git_commit_id":"` + sha + `"}`,
		map[string]any{"bash_command": "git commit -m secret", "git_commit_id": sha},
	} {
		out := Redact([]Record{{Signal: "logs", Name: Str("claude_code.tool_result"), Attributes: map[string]any{"tool_parameters": params, "tool_name": "Bash"}}})[0]
		if out.Attributes["sdf.git_commit_id"] != sha || out.Attributes["tool_parameters"] != nil || out.Attributes["tool_name"] != "Bash" {
			t.Fatalf("%v", out.Attributes)
		}
	}
}

func TestRedactWithKeepsContentForChosenRecords(t *testing.T) {
	msg := "upstream 503"
	sha := "0123456789abcdef0123456789abcdef01234567"
	in := []Record{
		{Signal: "traces", Name: Str("keep"), StatusMessage: &msg, Attributes: map[string]any{"prompt": "hello", "tool_parameters": `{"git_commit_id":"` + sha + `"}`}},
		{Signal: "traces", Name: Str("drop"), StatusCode: "ERROR", StatusMessage: &msg, Attributes: map[string]any{"prompt": "hello"}},
	}
	out := RedactWith(in, func(r Record) bool { return deref(r.Name) == "keep" })
	k, d := out[0], out[1]
	if k.Attributes["prompt"] != "hello" || k.Attributes[ContentKept] != nil || k.Attributes["sdf.git_commit_id"] != sha || k.Attributes["tool_parameters"] != nil {
		t.Fatalf("keep record %v %q", k.Attributes, deref(k.StatusMessage))
	}
	if k.Attributes["tool_parameters_bytes"] == nil {
		t.Fatalf("dropped tool_parameters left no byte count: %v", k.Attributes)
	}
	if d.Attributes["prompt"] != "hello" || deref(d.StatusMessage) != msg || d.Attributes[ContentKept] != nil {
		t.Fatalf("ERROR record %v %q", d.Attributes, deref(d.StatusMessage))
	}
	if in[0].Attributes["prompt"] != "hello" || in[0].Attributes["tool_parameters"] == nil || in[1].Attributes["prompt"] != "hello" {
		t.Fatal("caller's map changed")
	}
	if _, ok := in[0].Attributes[ContentKept]; ok {
		t.Fatal("caller's map changed")
	}
}
