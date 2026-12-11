package cli

import "testing"

func TestRecordedCommandMasksSecretFlagValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"plain", []string{"init", "grok", "--write"}, "init grok --write"},
		{"equals form", []string{"start", "--token=hunter2", "--port", "4318"}, "start --token=[redacted] --port 4318"},
		{"two-token form", []string{"start", "--token", "hunter2", "--port", "4318"}, "start --token [redacted] --port 4318"},
		{"single dash", []string{"start", "-otlp-token", "hunter2"}, "start -otlp-token [redacted]"},
		{"segment match", []string{"start", "--api-key", "k", "--password=p", "--client-secret", "s"}, "start --api-key [redacted] --password=[redacted] --client-secret [redacted]"},
		{"not a secret", []string{"prices", "refresh", "--out", "tokens.json"}, "prices refresh --out tokens.json"},
		{"flag last", []string{"start", "--token"}, "start --token"},
		{"url user and query", []string{"prices", "refresh", "--url", "http://alice:s3cr3t@127.0.0.1:8080/models.json?api_key=sk-live-1#top"}, "prices refresh --url http://[redacted]@127.0.0.1:8080/models.json?[redacted]"},
		{"url in equals form", []string{"prices", "refresh", "--url=https://example.com/m.json?key=k"}, "prices refresh --url=https://example.com/m.json?[redacted]"},
		{"url without secrets", []string{"prices", "refresh", "--url", "https://example.com/m.json"}, "prices refresh --url https://example.com/m.json"},
		{"url that does not parse", []string{"prices", "refresh", "--url", "http://alice:s3cr3t@[::1/m.json"}, "prices refresh --url [redacted]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactedCommand(tc.args); got != tc.want {
				t.Fatalf("redactedCommand(%q) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}
