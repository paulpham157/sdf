package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// hookCommitPayload is the OTLP body the post-commit hook sends: a
// repository and a working directory under HOME, a branch, and a sha.
func hookCommitPayload(home string) []byte {
	repo := home + "/src/sdf_session_hook_test_1"
	return []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"sdf-git-hook"}}]},"scopeLogs":[{"logRecords":[{"body":{"stringValue":"git.commit"},"attributes":[{"key":"sdf.git.repo","value":{"stringValue":"` + repo + `"}},{"key":"cwd","value":{"stringValue":"` + repo + `"}},{"key":"sdf.git.branch","value":{"stringValue":"feature/task-queue-bugfix"}},{"key":"sdf.git.sha","value":{"stringValue":"0123456789abcdef0123456789abcdef01234567"}}]}]}]}]}`)
}

// TestHookRedactLeavesPlainCommitPayloadByteIdentical: a commit payload
// with nothing secret in it posts as the same bytes, with no envelope,
// even when its repository sits under HOME.
func TestHookRedactLeavesPlainCommitPayloadByteIdentical(t *testing.T) {
	for _, home := range []string{"/home/dev", "/Users/dev", "/root", "/tmp/e2e-home"} {
		t.Setenv("HOME", home)
		raw := hookCommitPayload(home)
		got, err := hookRedactForEmit(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, raw) {
			t.Fatalf("HOME %s: plain commit payload changed:\n got %s\nwant %s", home, got, raw)
		}
	}
}

// TestHookRedactNeverRewritesIdentityAttributes: when a secret elsewhere
// is redacted, the repository and working directory the receiver links
// on stay exactly as sent, in OTLP attribute form and as a flat key.
func TestHookRedactNeverRewritesIdentityAttributes(t *testing.T) {
	home := "/home/dev"
	t.Setenv("HOME", home)
	repo := home + "/src/sdf_session_hook_test_1"
	otlp := strings.Replace(string(hookCommitPayload(home)), "git.commit", "git.commit "+hookEmitFixtureSecret, 1)
	session := `{"tool":"grok","session_id":"g1","edge":"open","cwd":"` + repo + `","access_token":"` + hookEmitFixtureSecret + `"}`
	for name, raw := range map[string]string{"otlp": otlp, "session": session} {
		got, err := hookRedactForEmit([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		text := string(got)
		if strings.Contains(text, hookEmitFixtureSecret) {
			t.Fatalf("%s: secret survived: %s", name, text)
		}
		if strings.Count(text, repo) != strings.Count(raw, repo) {
			t.Fatalf("%s: repository or cwd was rewritten: %s", name, text)
		}
		if strings.Contains(text, "~/") {
			t.Fatalf("%s: a path was rewritten with ~: %s", name, text)
		}
	}
}

// TestHookScanKeepsBranchNamesAndProse holds the strings that were
// mangled against a live receiver, and others like them. None is a secret.
func TestHookScanKeepsBranchNamesAndProse(t *testing.T) {
	t.Setenv("HOME", "/home/dev")
	for _, s := range []string{
		"feature/task-queue-bugfix",
		"risk-assessment-update",
		"disk-encryption-fix",
		"sdf_session_hook_test_1",
		"sdf_decision_brief_hooks_and_more_words",
		"use bearer authentication for the receiver",
		"Bearer authenticationIsConfiguredHere",
		"the authorization: header is documented",
		"refs/heads/ask-for-review-before-merging-this-branch",
		"/home/dev/src/sdf",
		"/Users/dev/Library/sdf",
	} {
		raw, _ := json.Marshal(map[string]string{"branch": s})
		got, err := hookRedactForEmit(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, raw) {
			t.Errorf("%q: posted %s", s, got)
		}
	}
}

// TestHookScanRemovesTokenShapes keeps the positive side: each value is
// token-shaped and is removed, alone or inside text. The values are built
// from parts so no source line reads as a credential.
func TestHookScanRemovesTokenShapes(t *testing.T) {
	tail := "Ab3dE5gH7jK9mN1pQ3sT5vW7"
	cases := map[string]string{
		"provider-key openai":    "s" + "k-proj-" + tail,
		"provider-key anthropic": "s" + "k-ant-api03-" + tail,
		"provider-key github":    "gh" + "p_" + tail + "Xy12Zw34Uv56",
		"provider-key aws":       "AK" + "IA" + "ABCDEFGH23456789",
		"provider-key slack":     "xo" + "xb-1234567890-" + tail,
		"sdf-token":              "sd" + "f_" + tail,
		"bearer":                 "Bearer " + tail,
		"authorization":          "Authorization: " + tail,
		"jwt":                    hookEmitFixtureSecret,
	}
	for name, secret := range cases {
		for _, s := range []string{secret, "value=" + secret + " end", "(" + secret + ")"} {
			raw, _ := json.Marshal(map[string]string{"v": s})
			got, err := hookRedactForEmit(raw)
			if err != nil {
				t.Fatal(err)
			}
			text := string(got)
			if bytes.Equal(got, raw) || strings.Contains(text, tail) || strings.Contains(text, hookEmitFixtureSecret) || strings.Contains(text, "ABCDEFGH23456789") {
				t.Errorf("%s: %q posted %s", name, s, text)
			}
		}
	}
}
