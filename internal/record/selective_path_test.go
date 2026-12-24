package record

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func selectiveEditResult(path string) Record {
	return grokLog("grok_code.tool_result", "sess-path", map[string]any{
		"tool_name": "search_replace", "tool_use_id": "call-edit-path", "success": true, "outcome": "success",
		"tool_parameters": map[string]any{
			"file_path": path, "old_string": selectiveEditOld, "new_string": selectiveEditNew, "content": selectiveEditNew,
		},
		"tool_output": "wrote " + path,
	})
}

func storedFilePath(t *testing.T, rec Record) string {
	t.Helper()
	out := Redact([]Record{rec})
	if len(out) != 1 {
		t.Fatalf("Redact returned %d records, want 1", len(out))
	}
	path, _ := out[0].Attributes["file_path"].(string)
	if path == "" {
		t.Fatalf("selective storage dropped the edited path: %v", out[0].Attributes)
	}
	return path
}

func TestSelectiveRedactStoresSecretShapedPathTokenAsRedacted(t *testing.T) {
	secret := "s" + "k-" + "PathFakeToken0123456789abcd"
	path := "/tmp/" + secret + "/main.go"
	got := storedFilePath(t, selectiveEditResult(path))
	if strings.Contains(got, secret) {
		t.Fatalf("secret-shaped token was stored in the kept path: %q", got)
	}
	if !strings.Contains(got, "<REDACTED>") {
		t.Fatalf("kept path did not store the secret-shaped token as <REDACTED>: %q", got)
	}

	ordinary := "/tmp/ordinary/main.go"
	if got := storedFilePath(t, selectiveEditResult(ordinary)); got != ordinary {
		t.Fatalf("ordinary path stored as %q, want %q", got, ordinary)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	underHome := home + "/src/main.go"
	if got := storedFilePath(t, selectiveEditResult(underHome)); got != "~/src/main.go" && got != underHome {
		t.Fatalf("home path stored as %q, want ~/src/main.go or the original", got)
	}
}

func TestSelectiveRedactCapsKeptFilePathAt2048Bytes(t *testing.T) {
	const pathCap = 2048

	short := "/tmp/" + strings.Repeat("a", pathCap-len("/tmp/"))
	if len(short) != pathCap {
		t.Fatalf("short path length %d, want %d", len(short), pathCap)
	}
	if got := storedFilePath(t, selectiveEditResult(short)); got != short {
		t.Fatalf("path of %d bytes stored as %d bytes, want unchanged", pathCap, len(got))
	}

	// A 3-byte rune starts at byte 2047, so a cut at 2048 would split it
	// unless the cap walks back to a UTF-8 boundary. The command cap in
	// this package writes no truncation marker, so the path cap is the
	// same: length, valid UTF-8, and a prefix of the original.
	long := "/tmp/" + strings.Repeat("b", 2047-len("/tmp/")) + "€" + strings.Repeat("c", 3000)
	if len(long) < 3000 {
		t.Fatalf("long path length %d, want at least 3000", len(long))
	}
	got := storedFilePath(t, selectiveEditResult(long))
	if len(got) > pathCap {
		t.Fatalf("kept path stored at %d bytes, want %d or fewer", len(got), pathCap)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("kept path is not valid UTF-8 after the cap")
	}
	if !strings.HasPrefix(long, got) {
		t.Fatalf("capped path %q is not a prefix of the original", got)
	}
}
