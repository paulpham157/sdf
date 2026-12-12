package brief_test

import (
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision/brief"
)

func TestFileSentences(t *testing.T) {
	got := brief.FileSentences("# Constraints\n")
	if len(got) != 0 {
		t.Fatalf("heading: %#v", got)
	}
	body := strings.Join([]string{
		"# Constraints",
		"",
		"  # still a heading",
		"Keep the store local.   ",
		"- Do not push until the user says so.",
		"* Quote the user.",
		"+ One line only.",
		"12. Counted item.",
		"not 1. a marker without the space rule",
		"",
	}, "\n")
	got = brief.FileSentences(body)
	want := []string{
		"Keep the store local.",
		"Do not push until the user says so.",
		"Quote the user.",
		"One line only.",
		"Counted item.",
		"not 1. a marker without the space rule",
	}
	if len(got) != len(want) {
		t.Fatalf("got %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
	// Two source lines stay two sentences.
	joined := brief.FileSentences("First line.\nSecond line.\n")
	if len(joined) != 2 || joined[0] != "First line." || joined[1] != "Second line." {
		t.Fatalf("join: %#v", joined)
	}
}

func TestCoversConstraintsFile(t *testing.T) {
	yes := []string{
		"/.github/** @paulpham157\n/CONSTRAINTS.md @paulpham157\n",
		"CONSTRAINTS.md @paulpham157\n",
		"# comment\n\n/CONSTRAINTS.md @paulpham157 extra\n",
		"/CONSTRAINTS.md @paulpham157\n*.md @someone\n/CONSTRAINTS.md @paulpham157\n",
	}
	for _, body := range yes {
		if !brief.CoversConstraintsFile(body) {
			t.Fatalf("want cover:\n%s", body)
		}
	}
	no := []string{
		"/.github/** @paulpham157\n",
		"* @paulpham157\n/CONSTRAINTS.md @paulpham157\n* @paulpham157\n",
		"/CONSTRAINTS.md @paulpham157\n/*.md @paulpham157\n",
		"/docs/** @paulpham157\n",
		"",
		"# only a comment\n",
		"/CONSTRAINTS.md\n",
	}
	for _, body := range no {
		if brief.CoversConstraintsFile(body) {
			t.Fatalf("want no cover:\n%s", body)
		}
	}
}

func TestFitSentencesHonorsByteCap(t *testing.T) {
	long := "Keep the store on this machine and do not copy it."
	short := "Short."
	render := func(r brief.Result) []byte {
		return []byte(brief.FormatTextWithConstraints(r.Constraints, brief.Result{}))
	}
	limit := len("# constraints\n") + len(short) + 1
	kept, used := brief.FitSentences([]string{long, short}, limit, render)
	if len(kept) != 1 || kept[0] != short {
		t.Fatalf("kept %#v", kept)
	}
	if used != limit {
		t.Fatalf("used %d", used)
	}
	none, n := brief.FitSentences([]string{long}, len("# constraints\n"), render)
	if none != nil || n != 0 {
		t.Fatalf("none %#v %d", none, n)
	}
	all, _ := brief.FitSentences([]string{short, long}, -1, render)
	if len(all) != 2 || all[0] != short || all[1] != long {
		t.Fatalf("all %#v", all)
	}
}

func TestFormatTextFileConstraints(t *testing.T) {
	text := brief.FormatTextWithConstraints([]string{"Keep the store local."}, brief.Result{})
	if text != "# constraints\nKeep the store local.\n" {
		t.Fatalf("%q", text)
	}
	quoted := brief.FormatTextWithConstraints([]string{"has\ta tab"}, brief.Result{})
	if quoted != "# constraints\n\"has\\ta tab\"\n" {
		t.Fatalf("%q", quoted)
	}
	plain := brief.FormatTextWithConstraints(nil, brief.Result{})
	if plain != "" {
		t.Fatalf("empty: %q", plain)
	}
}
