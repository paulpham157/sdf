package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/setup"
	"github.com/paulpham157/sdf/internal/summary"
)

// selectiveAlwaysOn is printed when a removed raw-content switch is used.
const selectiveAlwaysOn = "selective storage is always on"

// contentAgents maps the names the removed --store-content flag accepted
// to summary.ToolOf classes. Serve no longer calls this parser: the flag
// and SDF_STORE_CONTENT exit 2. The parser stays for its tests.
var contentAgents = map[string]string{
	"claude-code": "claude-code", "claude": "claude-code",
	"codex": "codex",
	"pi":    "pi",
	"qwen":  "qwen-code", "qwen-code": "qwen-code",
	"grok": "grok",
}

const contentAgentList = "claude-code, codex, pi, qwen-code, grok"

// storeContentSpec is the parsed value the removed --store-content flag
// and SDF_STORE_CONTENT variable used: off, every agent, or a set of agents.
type storeContentSpec struct {
	all    bool
	agents map[string]bool
}

func (s storeContentSpec) on() bool { return s.all || len(s.agents) > 0 }

// parseStoreContent reads the removed --store-content / SDF_STORE_CONTENT
// values: "", "0", "false", "off" (off); "1", "true", "on", "all" (every
// agent); or a comma-separated list of agent names, where all in the list
// means every agent. Production serve paths no longer call it.
func parseStoreContent(v string) (storeContentSpec, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "off", "no":
		return storeContentSpec{}, nil
	case "1", "true", "on", "yes", "all":
		return storeContentSpec{all: true}, nil
	}
	spec := storeContentSpec{agents: map[string]bool{}}
	all := false
	for _, part := range strings.Split(v, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		if name == "all" {
			all = true
			continue
		}
		if msg, removed := setup.RemovedSupportError(name); removed {
			return storeContentSpec{}, fmt.Errorf("%s", msg)
		}
		tool, ok := contentAgents[name]
		if !ok {
			return storeContentSpec{}, fmt.Errorf("unknown agent %q (want all, or a list of: %s)", part, contentAgentList)
		}
		spec.agents[tool] = true
	}
	if all {
		return storeContentSpec{all: true}, nil
	}
	if len(spec.agents) == 0 {
		return storeContentSpec{}, nil
	}
	return spec, nil
}

func (s storeContentSpec) keep() func(record.Record) bool {
	switch {
	case s.all:
		return func(record.Record) bool { return true }
	case len(s.agents) > 0:
		agents := s.agents
		return func(rec record.Record) bool { return agents[summary.ToolOf(rec)] }
	}
	return nil
}

func (s storeContentSpec) describe() string {
	if s.all {
		return "every agent"
	}
	names := make([]string, 0, len(s.agents))
	for name := range s.agents {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
