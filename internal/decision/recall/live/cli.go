package live

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulpham157/sdf/internal/decision/recall/judge"
)

// UsageLine is the command synopsis.
const UsageLine = "usage: sdf-recall [--agents id,id] [--scenarios name,name] [--k N] [--parallel N] [--out DIR] [--merge a.json,b.json] [--compare a.json,b.json] [--harness skill-only|autolink] [--export-sessions DIR] [--db PATH] [--limit N] [--content] [--propose-sessions DIR] [--score-review FILE] [--judge] [--judge-cases DIR] [--judge-provider openai|anthropic] [--judge-model MODEL] [--judge-base-url URL] [--judge-key-env NAME] [--judge-cache DIR] [--json] [--markdown] [--install] [--no-install]"

// runnerFromOpt builds the judge. Tests replace it with a fake.
var runnerFromOpt = realRunnerFromOpt

// RunCLI is the sdf-recall command. A missing judge key is exit 2 only
// when --judge or --judge-cases is set. With neither, an empty live key
// skips and exits 0.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opt := ConfigFromEnv()
	opt, mode, err := ParseArgs(args, opt)
	if err != nil {
		fmt.Fprintf(stderr, "sdf-recall: %s\n", redact(err.Error(), opt.Key))
		fmt.Fprintln(stderr, UsageLine)
		return 2
	}
	opt = opt.withDefaults()
	if opt.OutDir == "" && len(opt.Merge) == 0 && opt.JudgeCases == "" && len(opt.Compare) == 0 && opt.Harness == "" && opt.ExportSessions == "" && opt.ProposeSessions == "" && opt.ScoreReview == "" {
		opt.OutDir = "sdf-recall-out"
	}
	if (opt.Judge || opt.JudgeCases != "") && opt.JudgeCache == "" {
		out := opt.OutDir
		if out == "" {
			out = "sdf-recall-out"
		}
		opt.JudgeCache = filepath.Join(out, "judge-cache")
	}
	switch {
	case len(opt.Compare) == 2:
		cmp, err := CompareFiles(opt.Compare[0], opt.Compare[1])
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", err)
			return 1
		}
		return writeMode(stdout, stderr, mode, cmp.Markdown(), cmp.JSON)
	case opt.Harness != "":
		rep, err := measureHarness(opt.Harness)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", err)
			return 1
		}
		return writeMode(stdout, stderr, mode, rep.Markdown(), rep.JSON)
	case opt.ExportSessions != "":
		md, js, err := exportSessions(opt)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", err)
			return 1
		}
		return writeMode(stdout, stderr, mode, md, func() (string, error) { return js, nil })
	case opt.ProposeSessions != "":
		if code, ok := judgeReady(opt, stderr); !ok {
			return code
		}
		client, err := proposeClientFromOpt(opt)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", redact(err.Error(), os.Getenv(opt.JudgeKeyEnv)))
			return 2
		}
		md, js, err := proposeSessions(ctx, opt, client)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", redact(err.Error(), os.Getenv(opt.JudgeKeyEnv)))
			return 1
		}
		return writeMode(stdout, stderr, mode, md, func() (string, error) { return js, nil })
	case opt.ScoreReview != "":
		md, js, err := scoreReview(opt.ScoreReview)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", err)
			return 1
		}
		return writeMode(stdout, stderr, mode, md, func() (string, error) { return js, nil })
	case opt.JudgeCases != "":
		if code, ok := judgeReady(opt, stderr); !ok {
			return code
		}
		runner, err := runnerFromOpt(opt)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", redact(err.Error(), opt.Key))
			return 2
		}
		rep, err := JudgeCaseDir(ctx, opt, runner)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", redact(err.Error(), opt.Key))
			return 1
		}
		return writeMode(stdout, stderr, mode, rep.Markdown(), rep.JSON)
	default:
		if opt.Judge {
			if code, ok := judgeReady(opt, stderr); !ok {
				return code
			}
			runner, err := runnerFromOpt(opt)
			if err != nil {
				fmt.Fprintf(stderr, "sdf-recall: %s\n", redact(err.Error(), opt.Key))
				return 2
			}
			opt.JudgeRunner = runner
		}
		rep, err := Run(ctx, opt)
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", redact(err.Error(), opt.Key))
			return ExitCode(ctx, err)
		}
		if rep.Skipped {
			fmt.Fprintln(stderr, "sdf-recall: skipped, no API key (set SDF_RECALL_API_KEY)")
		}
		code := writeMode(stdout, stderr, mode, rep.Markdown(), rep.JSON)
		if code != 0 {
			return code
		}
		if code := ExitCode(ctx, nil); code != 0 {
			return code
		}
		return 0
	}
}

func judgeKeyEnv(opt Options) string {
	env := strings.TrimSpace(opt.JudgeKeyEnv)
	if env == "" {
		return judge.DefaultKeyEnv
	}
	return env
}

func judgeKeyMissing(opt Options) bool {
	return strings.TrimSpace(os.Getenv(judgeKeyEnv(opt))) == ""
}

// judgeReady returns before a client is built. An empty base URL skips
// and exits 0. A set base URL with an empty key or an empty model exits 2.
func judgeReady(opt Options, stderr io.Writer) (int, bool) {
	if opt.JudgeBaseURL == "" {
		writeJudgeSkip(opt, stderr)
		return 0, false
	}
	if judgeKeyMissing(opt) {
		fmt.Fprintf(stderr, "sdf-recall: judge requires %s\n", judgeKeyEnv(opt))
		return 2, false
	}
	if opt.JudgeModel == "" {
		fmt.Fprintln(stderr, "sdf-recall: judge model is empty")
		return 2, false
	}
	return 0, true
}

func writeJudgeSkip(opt Options, stderr io.Writer) {
	if judgeKeyMissing(opt) {
		fmt.Fprintf(stderr, "sdf-recall: skipped, judge base URL and %s are unset\n", judgeKeyEnv(opt))
		return
	}
	fmt.Fprintln(stderr, "sdf-recall: skipped, judge base URL is unset")
}

func realRunnerFromOpt(opt Options) (judge.Runner, error) {
	key := strings.TrimSpace(os.Getenv(opt.JudgeKeyEnv))
	if key == "" {
		return nil, fmt.Errorf("judge requires %s", opt.JudgeKeyEnv)
	}
	client, err := judge.NewClient(judge.Config{
		Provider: opt.JudgeProvider,
		BaseURL:  opt.JudgeBaseURL,
		Model:    opt.JudgeModel,
		APIKey:   key,
	})
	if err != nil {
		return nil, err
	}
	cache, err := judge.OpenCache(opt.JudgeCache)
	if err != nil {
		return nil, err
	}
	return &judge.Cached{Client: client, Cache: cache, Model: opt.JudgeModel, Provider: opt.JudgeProvider}, nil
}

func writeMode(stdout, stderr io.Writer, mode Mode, markdown string, jsonFn func() (string, error)) int {
	if mode != ModeJSON {
		if _, err := io.WriteString(stdout, markdown); err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", err)
			return 1
		}
	}
	if mode != ModeMarkdown {
		body, err := jsonFn()
		if err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", err)
			return 1
		}
		if _, err := io.WriteString(stdout, body); err != nil {
			fmt.Fprintf(stderr, "sdf-recall: %s\n", err)
			return 1
		}
	}
	return 0
}
