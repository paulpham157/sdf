package cli

import (
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/record"
)

func TestParseStoreContent(t *testing.T) {
	for _, off := range []string{"", "0", "false", "off", "no", " , "} {
		spec, err := parseStoreContent(off)
		if err != nil || spec.on() || spec.keep() != nil {
			t.Fatalf("%q: %+v %v", off, spec, err)
		}
	}
	for _, all := range []string{"1", "true", "on", "yes", "all", "ALL"} {
		spec, err := parseStoreContent(all)
		if err != nil || !spec.all || spec.describe() != "every agent" {
			t.Fatalf("%q: %+v %v", all, spec, err)
		}
	}
	spec, err := parseStoreContent("qwen, claude ,pi")
	if err != nil || spec.describe() != "claude-code, pi, qwen-code" {
		t.Fatalf("%+v %v", spec, err)
	}
	keep := spec.keep()
	if !keep(record.Record{ServiceName: record.Str("claude-code")}) || keep(record.Record{ServiceName: record.Str("codex")}) {
		t.Fatal("per-agent keep")
	}
	if spec, err := parseStoreContent("all,qwen"); err != nil || !spec.all {
		t.Fatalf("all,qwen: %+v %v", spec, err)
	}
	if _, err := parseStoreContent("all,cursor"); err == nil {
		t.Fatal("unknown agent accepted next to all")
	}
	if _, err := parseStoreContent("claude,cursor"); err == nil {
		t.Fatal("unknown agent accepted")
	}
	if _, err := parseStoreContent("grok-cli"); err == nil {
		t.Fatal("old name accepted as a flag")
	}
	for _, name := range []string{"copilot", "copilot-cli", "opencode", "gemini", "gemini-cli", "agy", "antigravity"} {
		_, err := parseStoreContent(name)
		if err == nil || !strings.Contains(err.Error(), "was removed in this release") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	spec, err = parseStoreContent("grok")
	if err != nil || spec.describe() != "grok" {
		t.Fatalf("%+v %v", spec, err)
	}
	keep = spec.keep()
	if !keep(record.Record{ServiceName: record.Str("grok-cli")}) || !keep(record.Record{ServiceName: record.Str("grok")}) || keep(record.Record{ServiceName: record.Str("codex")}) {
		t.Fatal("grok did not keep grok telemetry")
	}
}
