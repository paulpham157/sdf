package live

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// guardRun builds Options whose upstream counts requests and whose LookPath
// counts CLI lookups. A run rejected before any proxy or agent starts
// leaves both at zero.
func guardRun(t *testing.T, agents []string, model, openai, anthropic string) (Options, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var hits, lookups atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected", http.StatusTeapot)
	}))
	t.Cleanup(upstream.Close)
	look := stubLook(t)
	opt := Options{
		Agents:       agents,
		FixtureNames: []string{"decide-commit"},
		K:            1,
		Key:          testKey,
		Model:        model,
		Install:      false,
		LookPath: func(name string) (string, error) {
			lookups.Add(1)
			return look(name)
		},
	}
	if openai != "" {
		opt.OpenAIBase = upstream.URL + "/v1"
	}
	if anthropic != "" {
		opt.AnthropicBase = upstream.URL
	}
	return opt, &hits, &lookups
}

func TestEmptyModelFailsBeforeAgentOrUpstream(t *testing.T) {
	for _, model := range []string{"", "   ", "\t"} {
		opt, hits, lookups := guardRun(t, []string{"grok"}, model, "openai", "anthropic")
		_, err := Run(context.Background(), opt)
		if err == nil {
			t.Errorf("model %q: empty model was accepted", model)
			continue
		}
		if !strings.Contains(err.Error(), "SDF_RECALL_MODEL") {
			t.Errorf("model %q: error does not name SDF_RECALL_MODEL: %v", model, err)
		}
		if hits.Load() != 0 || lookups.Load() != 0 {
			t.Errorf("model %q: upstream hits %d, CLI lookups %d; want 0 and 0", model, hits.Load(), lookups.Load())
		}
	}
}

func TestEmptyModelCLIExitsNonZero(t *testing.T) {
	t.Setenv("SDF_RECALL_API_KEY", testKey)
	t.Setenv("SDF_RECALL_BASE_URL", "https://example.test/v1")
	t.Setenv("SDF_RECALL_OPENAI_BASE_URL", "")
	t.Setenv("SDF_RECALL_ANTHROPIC_BASE_URL", "https://example.test")
	t.Setenv("SDF_RECALL_MODEL", "")
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--agents", "grok", "--no-install", "--out", t.TempDir()}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("exit 0 with empty model: %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "SDF_RECALL_MODEL") {
		t.Fatalf("stderr does not name SDF_RECALL_MODEL: %q", stderr.String())
	}
}

func TestBaseURLRequiredOnlyForSelectedAgents(t *testing.T) {
	cases := []struct {
		name      string
		agents    []string
		openai    string
		anthropic string
		missing   []string
		notNamed  []string
	}{
		{name: "grok without openai base", agents: []string{"grok"}, anthropic: "a",
			missing: []string{"SDF_RECALL_BASE_URL"}},
		{name: "grok with openai base only", agents: []string{"grok"}, openai: "o"},
		{name: "pi and qwen with openai base only", agents: []string{"pi", "qwen"}, openai: "o"},
		{name: "claude without anthropic base", agents: []string{"claude-code"}, openai: "o",
			missing: []string{"SDF_RECALL_ANTHROPIC_BASE_URL"}},
		{name: "claude with anthropic base only", agents: []string{"claude-code"}, anthropic: "a"},
		{name: "both, anthropic base missing", agents: []string{"grok", "claude-code"}, openai: "o",
			missing: []string{"SDF_RECALL_ANTHROPIC_BASE_URL"}, notNamed: []string{"SDF_RECALL_BASE_URL"}},
		{name: "both, openai base missing", agents: []string{"pi", "claude-code"}, anthropic: "a",
			missing: []string{"SDF_RECALL_BASE_URL"}, notNamed: []string{"SDF_RECALL_ANTHROPIC_BASE_URL"}},
		{name: "default agents, both missing", openai: "", anthropic: "",
			missing: []string{"SDF_RECALL_BASE_URL", "SDF_RECALL_ANTHROPIC_BASE_URL"}},
		{name: "default agents, anthropic missing", openai: "o",
			missing: []string{"SDF_RECALL_ANTHROPIC_BASE_URL"}, notNamed: []string{"SDF_RECALL_BASE_URL"}},
		{name: "codex only needs no base", agents: []string{"codex"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opt, hits, lookups := guardRun(t, tc.agents, "model-under-test", tc.openai, tc.anthropic)
			_, err := Run(context.Background(), opt)
			if len(tc.missing) == 0 {
				if err != nil && rejectedLiveEnv(err) {
					t.Fatalf("rejected a model or base the selected agents do not need: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("missing base was accepted")
			}
			for _, name := range tc.missing {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("error does not name %s: %v", name, err)
				}
			}
			for _, name := range tc.notNamed {
				if strings.Contains(err.Error(), name) {
					t.Errorf("error names %s, which is set: %v", name, err)
				}
			}
			if hits.Load() != 0 || lookups.Load() != 0 {
				t.Errorf("upstream hits %d, CLI lookups %d; want 0 and 0", hits.Load(), lookups.Load())
			}
		})
	}
}

// rejectedLiveEnv reports whether err is the live env check refusing to
// start. Its messages name SDF_RECALL_MODEL or a *_BASE_URL variable and
// end in "is empty" or "are empty"; the old message was "base URL is empty".
func rejectedLiveEnv(err error) bool {
	msg := err.Error()
	if !strings.Contains(msg, "is empty") && !strings.Contains(msg, "are empty") {
		return false
	}
	return strings.Contains(msg, "SDF_RECALL_") || strings.Contains(msg, "BASE_URL") || strings.Contains(msg, "base URL")
}
