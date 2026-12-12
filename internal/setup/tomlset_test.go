package setup

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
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

func TestSetTableBoolsKeepsBOM(t *testing.T) {
	in := "\uFEFF[telemetry]\notel_enabled = true\n"
	out, err := setTableBools([]byte(in), "telemetry", grokLogKeys, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "\uFEFF[telemetry]\n") {
		t.Fatalf("BOM not kept: %q", out)
	}
	for _, key := range grokLogKeys {
		if !strings.Contains(string(out), key+" = true") {
			t.Fatalf("missing %s in %q", key, out)
		}
	}
}

func TestSetTableBoolsIgnoresMultilineStringContent(t *testing.T) {
	str := `note = """
[telemetry]
otel_log_user_prompts = false
otel_log_assistant_responses = false
otel_log_tool_details = false
otel_log_tool_content = false
"""
`
	in := str + "\n[telemetry]\notel_enabled = true\n"
	out, err := setTableBools([]byte(in), "telemetry", grokLogKeys, true)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.HasPrefix(text, str) {
		t.Fatalf("string content changed: %q", text)
	}
	tail := text[len(str):]
	for _, key := range grokLogKeys {
		if !strings.Contains(tail, key+" = true") {
			t.Fatalf("missing %s in the real table: %q", key, text)
		}
	}
}

func TestSetTableBoolsEdgeForms(t *testing.T) {
	cases := map[string]string{
		"commented-out key": "[telemetry]\n# otel_log_user_prompts = false\n",
		"inline comment":    "[telemetry]\notel_log_user_prompts = false # keep\n",
		"no final newline":  "[telemetry]\notel_enabled = true",
		"sub-table only":    "[telemetry.extra]\nx = 1\n",
		"crlf":              "[telemetry]\r\notel_log_user_prompts = false\r\n",
		"quoted header":     "[\"telemetry\"]\notel_log_user_prompts = false\n",
		"quoted key":        "[telemetry]\n\"otel_log_user_prompts\" = false\n",
		"spaced header":     "[ telemetry ]\notel_log_user_prompts = false\n",
		"inline table":      "telemetry = { otel_enabled = false, sub = { a = 1 } }\n",
		"dotted keys":       "telemetry.otel_enabled = false\n\n[other]\nz = 1\n",
		"header comment":    "[telemetry] # mine\notel_enabled = true\n",
		"multiline array":   "arr = [\n  1,\n  2,\n]\n\n[telemetry]\notel_enabled = true\n",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := setTableBools([]byte(in), "telemetry", grokLogKeys, true)
			if err != nil {
				t.Fatal(err)
			}
			text := string(out)
			var doc map[string]any
			if _, err := toml.Decode(text, &doc); err != nil {
				t.Fatalf("invalid TOML: %v in %q", err, text)
			}
			tel, _ := doc["telemetry"].(map[string]any)
			for _, key := range grokLogKeys {
				if tel[key] != true {
					t.Fatalf("%s = %#v, want true in %q", key, tel[key], text)
				}
			}
			if strings.Contains(in, "# keep") && !strings.Contains(text, "true # keep") {
				t.Fatalf("inline comment lost: %q", text)
			}
			if strings.Contains(in, "\r\n") && strings.Count(text, "\n") != strings.Count(text, "\r\n") {
				t.Fatalf("CRLF not kept: %q", text)
			}
			again, err := setTableBools(out, "telemetry", grokLogKeys, true)
			if err != nil {
				t.Fatal(err)
			}
			if string(again) != text {
				t.Fatalf("not idempotent: %q then %q", text, again)
			}
		})
	}
}
