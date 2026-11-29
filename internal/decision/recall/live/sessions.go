package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulpham157/sdf/internal/decision/recall"
	"github.com/paulpham157/sdf/internal/decision/recall/corpus"
	"github.com/paulpham157/sdf/internal/decision/recall/judge"
	"github.com/paulpham157/sdf/internal/store"
)

// proposeClientFromOpt builds the proposal client. Tests replace it.
var proposeClientFromOpt = realProposeClient

func measureHarness(name string) (recall.Report, error) {
	switch name {
	case "skill-only":
		return recall.Measure(recall.SkillOnly{})
	case "autolink":
		return recall.Measure(recall.AutoLink{})
	default:
		return recall.Report{}, fmt.Errorf("--harness must be skill-only or autolink")
	}
}

func exportSessions(opt Options) (string, string, error) {
	db := opt.DB
	if db == "" {
		db = "sdf-telemetry.sqlite"
	}
	st, err := store.OpenReadOnly(db)
	if err != nil {
		return "", "", err
	}
	defer st.Close()
	cases, err := corpus.Export(st, corpus.ExportOptions{Limit: opt.SessionLimit, Content: opt.Content})
	if err != nil {
		return "", "", err
	}
	if err := corpus.WriteDir(opt.ExportSessions, cases); err != nil {
		return "", "", err
	}
	raw, err := os.ReadFile(filepath.Join(opt.ExportSessions, "manifest.json"))
	if err != nil {
		return "", "", err
	}
	md := fmt.Sprintf("# Session export\n\nWrote %d session cases to `%s`. Content included: %t.\n\nThe default export omits log bodies. `--content` copies them. Do not commit this directory.\n", len(cases), opt.ExportSessions, opt.Content)
	return md, string(raw), nil
}

func proposeSessions(ctx context.Context, opt Options, client judge.Client) (string, string, error) {
	cases, err := corpus.ReadDir(opt.ProposeSessions)
	if err != nil {
		return "", "", err
	}
	cacheDir := opt.JudgeCache
	if cacheDir == "" {
		cacheDir = filepath.Join(opt.ProposeSessions, "propose-cache")
	}
	cache, err := corpus.OpenCache(cacheDir)
	if err != nil {
		return "", "", err
	}
	results := make([]corpus.Result, 0, len(cases))
	invalid, abstain := 0, 0
	for _, cas := range cases {
		res, err := corpus.Propose(ctx, client, cache, opt.JudgeProvider, opt.JudgeModel, cas)
		if err != nil {
			return "", "", err
		}
		if res.Invalid {
			invalid++
		}
		if res.Proposal.Abstain {
			abstain++
		}
		results = append(results, res)
	}
	file, err := corpus.BuildReview(cases, results)
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(opt.ProposeSessions, "review.json")
	if err := corpus.WriteReview(path, file); err != nil {
		return "", "", err
	}
	summary := map[string]any{
		"schema":   corpus.SchemaReview,
		"path":     path,
		"sessions": len(cases),
		"invalid":  invalid,
		"abstain":  abstain,
	}
	body, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return "", "", err
	}
	md := fmt.Sprintf("# Proposed labels\n\nWrote `%s`. Sessions %d. Invalid %d. Abstain %d.\n\nEach label is pending. Set a label to accept, override, or reject, then set the session review to accept. Score with `--score-review`. Do not commit this file when it holds session text.\n", path, len(cases), invalid, abstain)
	return md, string(body) + "\n", nil
}

func scoreReview(path string) (string, string, error) {
	file, err := corpus.ReadReviewFile(path)
	if err != nil {
		return "", "", err
	}
	rep, err := corpus.Score(file)
	if err != nil {
		return "", "", err
	}
	js, err := rep.JSON()
	if err != nil {
		return "", "", err
	}
	return rep.Markdown(), js, nil
}

func realProposeClient(opt Options) (judge.Client, error) {
	key := strings.TrimSpace(os.Getenv(opt.JudgeKeyEnv))
	if key == "" {
		return nil, fmt.Errorf("judge requires %s", opt.JudgeKeyEnv)
	}
	return judge.NewClient(judge.Config{
		Provider: opt.JudgeProvider,
		BaseURL:  opt.JudgeBaseURL,
		Model:    opt.JudgeModel,
		APIKey:   key,
	})
}
