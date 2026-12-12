package setup

import (
	"strings"
	"testing"
)

func TestSetTableBoolsPreservesCommentsAndOtherKeys(t *testing.T) {
	in := "# keep me\nmodel = \"stay\"\n\n[telemetry]\notel_enabled = false\notel_endpoint = \"http://example:9\"\n# user comment\ncustom_key = \"keep\"\n"
	out, err := setTableBools([]byte(in), "telemetry", grokLogKeys, true)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, keep := range []string{"# keep me", "model = \"stay\"", "otel_enabled = false", "# user comment", "custom_key = \"keep\""} {
		if !strings.Contains(text, keep) {
			t.Fatalf("lost %q\n%s", keep, text)
		}
	}
	for _, key := range grokLogKeys {
		if !strings.Contains(text, key+" = true") {
			t.Fatalf("missing %s\n%s", key, text)
		}
	}
	again, err := setTableBools(out, "telemetry", grokLogKeys, true)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != text {
		t.Fatalf("second edit changed bytes:\n%s", again)
	}
}

func TestSetTableBoolsReplacesCodexPrompt(t *testing.T) {
	in := "model = \"stay\"\n\n[otel]\nenvironment = \"prod\"\nlog_user_prompt = false # kept\nexporter = \"none\"\n"
	out, err := setTableBools([]byte(in), "otel", []string{"log_user_prompt"}, true)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.Contains(text, "log_user_prompt = true # kept") || !strings.Contains(text, "environment = \"prod\"") || !strings.Contains(text, "exporter = \"none\"") {
		t.Fatal(text)
	}
}

func TestSetTableBoolsInlineAndDotted(t *testing.T) {
	inline := "model = \"keep\"\ntelemetry = { otel_enabled = false, note = \"a=b\" }\n"
	out, err := setTableBools([]byte(inline), "telemetry", []string{"otel_log_user_prompts"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "otel_enabled = false") || !strings.Contains(string(out), "note = \"a=b\"") || !strings.Contains(string(out), "otel_log_user_prompts = true") {
		t.Fatal(string(out))
	}
	dotted := "model = \"keep\"\ntelemetry.otel_enabled = false\n"
	out, err = setTableBools([]byte(dotted), "telemetry", []string{"otel_log_user_prompts"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "telemetry.otel_enabled = false") || !strings.Contains(string(out), "telemetry.otel_log_user_prompts = true") {
		t.Fatal(string(out))
	}
	sub := "[ telemetry.extra ]\nx = 1\n"
	out, err = setTableBools([]byte(sub), "telemetry", []string{"otel_log_user_prompts"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "[telemetry]") || !strings.Contains(string(out), "otel_log_user_prompts = true") || !strings.Contains(string(out), "x = 1") {
		t.Fatal(string(out))
	}
}
