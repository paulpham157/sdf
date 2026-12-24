//go:build e2e

package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/samplepath"
)

// Qwen Code exports every tool call's arguments (function_args) and the
// tool's error text whatever logPrompts says. The qwen samples carry a shell
// command, a write_file body, and stderr text marked SDF-FIXTURE-SECRET.
// None of it may reach the database, over either protocol.
func TestQwenToolArgumentsNeverReachTheDatabase(t *testing.T) {
	files := []string{"qwen_logs.json", "qwen_traces.json", "qwen_metrics.json"}
	for _, name := range files[:2] {
		body, err := os.ReadFile(filepath.Join(samplepath.Dir(), name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(body, []byte("SDF-FIXTURE-SECRET")) {
			t.Fatalf("%s has no SDF-FIXTURE-SECRET marker; the test would prove nothing", name)
		}
	}
	for _, protocol := range []string{"http", "grpc"} {
		db := ingest(t, files, protocol)
		matches, err := filepath.Glob(db + "*")
		if err != nil || len(matches) == 0 {
			t.Fatalf("%s: no database files: %v", protocol, err)
		}
		for _, path := range matches {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, banned := range []string{"func reset()", "SDF-FIXTURE-SECRET-write-file"} {
				if bytes.Contains(raw, []byte(banned)) {
					t.Fatalf("%s: %s contains %q", protocol, filepath.Base(path), banned)
				}
			}
		}
		if !dbHas(t, db, "go test ./internal/summary") {
			t.Fatalf("%s: shell command was not stored", protocol)
		}
		if !dbHas(t, db, "SDF-FIXTURE-SECRET-stderr") {
			t.Fatalf("%s: failed tool error text was not stored", protocol)
		}
		out := summarize(t, db, "--json")
		for _, want := range []string{`"session_id": "sample-qwen-1"`, `"run_shell_command"`, `"write_file"`} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s: summary lacks %s", protocol, want)
			}
		}
	}
}

// Workspace or system Qwen settings can turn on includeSensitiveSpanAttributes
// and logPrompts over what sdf init wrote. The span and log GenAI content
// (tool call arguments and results, input, output, and system messages)
// never reach the database. The hook error text stays.
func TestQwenSensitiveSpanAttributesNeverReachTheDatabase(t *testing.T) {
	files := []string{"qwen_sensitive_logs.json", "qwen_sensitive_traces.json"}
	for _, name := range files {
		body, err := os.ReadFile(filepath.Join(samplepath.Dir(), name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(body, []byte("SDF-FIXTURE-SECRET")) {
			t.Fatalf("%s has no SDF-FIXTURE-SECRET marker; the test would prove nothing", name)
		}
	}
	for _, protocol := range []string{"http", "grpc"} {
		db := ingest(t, files, protocol)
		matches, err := filepath.Glob(db + "*")
		if err != nil || len(matches) == 0 {
			t.Fatalf("%s: no database files: %v", protocol, err)
		}
		for _, path := range matches {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, banned := range []string{"sk-fixture", "BEGIN KEY", "SDF-FIXTURE-SECRET prompt", "SDF-FIXTURE-SECRET QWEN.md"} {
				if bytes.Contains(raw, []byte(banned)) {
					t.Fatalf("%s: %s contains %q", protocol, filepath.Base(path), banned)
				}
			}
		}
		if !dbHas(t, db, "hook stderr") {
			t.Fatalf("%s: hook error text was not stored", protocol)
		}
		out := summarize(t, db, "--json")
		for _, want := range []string{`"session_id": "sample-qwen-sensitive"`, `"run_shell_command"`} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s: summary lacks %s\n%s", protocol, want, out)
			}
		}
	}
}

var leakSamples = []string{"leak_logs.json", "leak_traces.json", "leak_metrics.json"}

func dbHas(t *testing.T, db, needle string) bool {
	t.Helper()
	matches, err := filepath.Glob(db + "*")
	if err != nil || len(matches) == 0 {
		t.Fatalf("no database files: %v", err)
	}
	for _, path := range matches {
		if strings.HasSuffix(path, ".bak") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(needle)) {
			return true
		}
	}
	return false
}

// Review's /tmp/r212 harness as samples: content from every agent, in every
// place it can hide. Selective storage keeps prompt and response text and
// the commit SHA, and drops the other leak markers, over either protocol.
func TestNoContentReachesTheDatabaseByDefault(t *testing.T) {
	for _, protocol := range []string{"http", "grpc"} {
		db := ingest(t, leakSamples, protocol)
		if !dbHas(t, db, "SDF-LEAK-01-qwen_code_log_prompt") || !dbHas(t, db, "SDF-LEAK-73-claude_code_log_response_text") {
			t.Fatalf("%s: prompt or response text was not stored", protocol)
		}
		for _, dropped := range []string{
			"SDF-LEAK-05-qwen_code_log_tool_output",
			"SDF-LEAK-16-qwen_code_log_function_args",
			"SDF-LEAK-146-body_string",
			"SDF-LEAK-142-nested_prompt",
			`"sdf.content":"kept"`,
		} {
			if dbHas(t, db, dropped) {
				t.Fatalf("%s: dropped marker %s reached the database", protocol, dropped)
			}
		}
		out := summarize(t, db, "--json")
		for _, want := range []string{`"session_id": "sample-leak-1"`, `"0123456789abcdef0123456789abcdef01234567"`} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s: summary lacks %s", protocol, want)
			}
		}
	}
}

// --store-content and SDF_STORE_CONTENT are removed. Selective storage is
// always on.
func TestStoreContentOptIn(t *testing.T) {
	db := filepath.Join(t.TempDir(), "telemetry.sqlite")
	cmd := exec.Command(binPath(t), "serve", "--store-content", "--db", db, "--port", "0")
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	text := strings.ToLower(string(out))
	if code != 2 || !strings.Contains(text, "selective storage") || !strings.Contains(text, "always on") {
		t.Fatalf("serve --store-content: %d %s", code, out)
	}
	t.Setenv("SDF_STORE_CONTENT", "all")
	cmd = exec.Command(binPath(t), "serve", "--db", db, "--port", "0")
	out, err = cmd.CombinedOutput()
	code = 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	text = strings.ToLower(string(out))
	if code != 2 || !strings.Contains(text, "selective storage") || !strings.Contains(text, "always on") {
		t.Fatalf("SDF_STORE_CONTENT=all: %d %s", code, out)
	}
}
