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
		{"url userinfo", []string{"prices", "refresh", "--url", "http://alice:s3cr3t@127.0.0.1:8080/models.json"}, "prices refresh --url http://127.0.0.1:8080/[redacted]"},
		{"url query", []string{"prices", "refresh", "--url", "https://example.com/m.json?api_key=k1"}, "prices refresh --url https://example.com/[redacted]"},
		{"url fragment", []string{"prices", "refresh", "--url", "http://127.0.0.1:18998/models.json#access_token=FRAG222"}, "prices refresh --url http://127.0.0.1:18998/[redacted]"},
		{"url path", []string{"prices", "refresh", "--url", "http://127.0.0.1:18998/api/PATHKEY111/models.json"}, "prices refresh --url http://127.0.0.1:18998/[redacted]"},
		{"url path and fragment", []string{"prices", "refresh", "--url", "http://127.0.0.1:18998/api/PATHKEY111/models.json#access_token=FRAG222"}, "prices refresh --url http://127.0.0.1:18998/[redacted]"},
		{"url user and query", []string{"prices", "refresh", "--url", "http://alice:s3cr3t@127.0.0.1:8080/models.json?api_key=k1#top"}, "prices refresh --url http://127.0.0.1:8080/[redacted]"},
		{"url in equals form", []string{"prices", "refresh", "--url=https://example.com/m.json?key=k"}, "prices refresh --url=https://example.com/[redacted]"},
		{"url scheme and host", []string{"prices", "refresh", "--url", "https://example.com"}, "prices refresh --url https://example.com"},
		{"url scheme and host with port", []string{"prices", "refresh", "--url", "http://127.0.0.1:18998"}, "prices refresh --url http://127.0.0.1:18998"},
		{"url upper-case scheme and host", []string{"prices", "refresh", "--url", "HTTP://Example.COM:8080"}, "prices refresh --url HTTP://Example.COM:8080"},
		{"url upper-case scheme and host in equals form", []string{"prices", "refresh", "--url=HTTP://Example.COM:8080"}, "prices refresh --url=HTTP://Example.COM:8080"},
		{"url path is only slash", []string{"prices", "refresh", "--url", "https://example.com/"}, "prices refresh --url https://example.com/[redacted]"},
		{"url upper-case scheme", []string{"prices", "refresh", "--url", "HTTP://Example.COM:8080/secret"}, "prices refresh --url http://Example.COM:8080/[redacted]"},
		{"url ipv6 with port", []string{"prices", "refresh", "--url", "http://[::1]:8080/secret"}, "prices refresh --url http://[::1]:8080/[redacted]"},
		{"url ipv6 scheme and host", []string{"prices", "refresh", "--url", "http://[::1]:8080"}, "prices refresh --url http://[::1]:8080"},
		{"argument with scheme is not a url flag", []string{"prices", "refresh", "see://this/PATHKEY111"}, "prices refresh see://this/[redacted]"},
		{"url that does not parse", []string{"prices", "refresh", "--url", "http://alice:s3cr3t@[::1/m.json"}, "prices refresh --url [redacted]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactedCommand(tc.args); got != tc.want {
				t.Fatalf("redactedCommand(%q) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}
