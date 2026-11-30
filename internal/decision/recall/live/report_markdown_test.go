package live

import (
	"strings"
	"testing"
)

func TestMarkdownKeepsWarningsAndJudge(t *testing.T) {
	rep := Report{
		Model: "m",
		K:     1,
		Agents: []AgentReport{{
			ID:      "opencode",
			Status:  statusMeasured,
			Warning: "warning: install failed",
			Scenarios: []ScenarioReport{{
				Name: "reject",
				Judge: &JudgeBlock{
					Provider: "openai",
					Model:    "m",
					Prompt:   "judge-rubric-v1",
				},
			}},
		}},
		Judge: &JudgeBlock{
			Provider: "openai",
			Model:    "m",
			Prompt:   "judge-rubric-v1",
		},
	}
	text := rep.Markdown()
	warnings := strings.Index(text, "## Warnings")
	judge := strings.Index(text, "## LLM judge")
	if warnings < 0 || judge < 0 || warnings > judge {
		t.Fatalf("warnings at %d, judge at %d\n%s", warnings, judge, text)
	}
}
