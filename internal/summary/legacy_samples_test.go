package summary

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
)

// These fixtures are the Copilot CLI and Gemini CLI sample shapes from
// before those agents were dropped. They stay under testdata, not
// tests/samples, so they are not treated as supported-agent fixtures.

func loadLegacySignal(t *testing.T, signal, name string) []record.Record {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "legacy", name))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := otlp.Decode(signal, body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func legacySession(t *testing.T, report Report, id string) SessionSummary {
	t.Helper()
	for _, s := range report.Sessions {
		if s.SessionID == id {
			return s
		}
	}
	t.Fatalf("no session %s in %#v", id, report.Sessions)
	return SessionSummary{}
}

func TestLegacyCopilotAndGeminiSamplesHaveUnknownCost(t *testing.T) {
	t.Run("copilot", func(t *testing.T) {
		rows := append(loadLegacySignal(t, "traces", "copilot_traces.json"), loadLegacySignal(t, "metrics", "copilot_metrics.json")...)
		s := legacySession(t, Summarize(rows, false), "sample-copilot-1")
		if s.Tool != "unknown" {
			t.Fatalf("tool %q", s.Tool)
		}
		if s.ComputedCost == nil || s.ComputedCost.Status != "unknown" || s.ComputedCost.USD != "" {
			t.Fatalf("computed cost should be unknown: %#v", s.ComputedCost)
		}
		if deref(s.DurationSource) != "observed_window" {
			t.Fatalf("duration source %q, want observed_window", deref(s.DurationSource))
		}
	})
	t.Run("gemini", func(t *testing.T) {
		rows := loadLegacySignal(t, "logs", "gemini_logs.json")
		rows = append(rows, loadLegacySignal(t, "metrics", "gemini_metrics.json")...)
		rows = append(rows, loadLegacySignal(t, "traces", "gemini_traces.json")...)
		s := legacySession(t, Summarize(rows, false), "sample-gemini-1")
		if s.Tool != "unknown" {
			t.Fatalf("tool %q", s.Tool)
		}
		if s.ComputedCost == nil || s.ComputedCost.Status != "unknown" || s.ComputedCost.USD != "" {
			t.Fatalf("computed cost should be unknown: %#v", s.ComputedCost)
		}
		if deref(s.DurationSource) != "observed_window" {
			t.Fatalf("duration source %q, want observed_window", deref(s.DurationSource))
		}
	})
}
