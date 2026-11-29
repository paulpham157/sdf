package live

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/decision/recall/judge"
)

const (
	defaultModel       = "deepseek/deepseek-v4.1-flash-1017-free"
	defaultOpenAI      = "https://api.tokenrouter.com/v1"
	defaultAnthropic   = "https://api.tokenrouter.com"
	defaultK           = 5
	defaultMaxTurns    = 30
	defaultMaxTokens   = 1_000_000
	defaultRetries     = 4
	defaultHTTPTimeout = 90 * time.Second
	defaultRunTimeout  = 5 * time.Minute
	defaultParallel    = 1

	schemaLive = "sdf.decision.recall.live/v1"
)

// Options is one live measurement. The zero Key skips the run. Bases are
// the provider URLs the local proxy forwards to, not URLs written into a
// committed file.
type Options struct {
	Agents []string
	// FixtureNames limits the scenarios. Empty runs every embedded fixture.
	FixtureNames []string
	// Merge pools JSON reports from earlier invocations instead of running.
	Merge         []string
	K             int
	Parallel      int
	OutDir        string
	Model         string
	OpenAIBase    string
	AnthropicBase string
	Key           string
	Install       bool
	MaxTurns      int
	MaxTokens     int
	Retries       int
	HTTPTimeout   time.Duration
	RunTimeout    time.Duration
	SkillDir      string
	SDFBin        string
	// LookPath resolves a CLI name. Nil uses exec.LookPath.
	LookPath func(string) (string, error)
	// ExtraEnv is added to the agent process. Values that contain Key are
	// dropped. It cannot override the key variables.
	ExtraEnv map[string]string
	// Backoff is the wait before retry attempt n, starting at 0. Nil uses
	// exponential backoff from 200ms, capped at 5s.
	Backoff func(attempt int) time.Duration
	// HTTPClient is the proxy's upstream client. Nil uses a client that
	// does not follow redirects.
	HTTPClient *http.Client
	// execCmd runs npm, git, and go. Nil uses os/exec. Tests set it so
	// they do not run npm or use the network. A bare name is resolved
	// before this is called when the prefix has that binary.
	execCmd func(ctx context.Context, name string, args []string, dir string, env []string) ([]byte, error)

	// Judge enables LLM labeling. The key is read from JudgeKeyEnv when
	// the command runs. It is not stored on this struct.
	Judge         bool
	JudgeProvider string
	JudgeModel    string
	JudgeBaseURL  string
	JudgeKeyEnv   string
	JudgeCache    string
	// JudgeCases reads saved case files and does not start an agent.
	JudgeCases string
	// Compare is baseline JSON and candidate JSON. It does not start an agent.
	Compare []string
	// Harness runs the labeled fixture pipeline and does not start an agent.
	// skill-only or autolink.
	Harness string
	// ExportSessions writes recent sessions from DB. It does not call a model.
	ExportSessions string
	// DB is the store for --export-sessions. Empty is sdf-telemetry.sqlite.
	DB string
	// SessionLimit is how many recent sessions to export. 0 means 50.
	SessionLimit int
	// Content copies log bodies into the export. The default omits them.
	Content bool
	// ProposeSessions reads an export directory, asks the judge for labels,
	// and writes review.json there.
	ProposeSessions string
	// ScoreReview scores a review file. It does not call a model.
	ScoreReview string
	// JudgeRunner labels one case. The command sets it. Tests set a fake.
	JudgeRunner judge.Runner

	// Local proxy bases, set by Run after the proxy listens. Agent CLIs
	// are pointed here. The report keeps the upstream bases.
	proxyOpenAI    string
	proxyAnthropic string
	// cliPrefix is a runner-owned npm prefix. Empty means do not install.
	cliPrefix string
}

// ConfigFromEnv reads the measurement settings. An empty key means skip.
// SDF_RECALL_OPENAI_BASE_URL wins over SDF_RECALL_BASE_URL. The Anthropic
// base does not fall back to the OpenAI base, because that URL already
// ends in /v1 and Claude appends /v1/messages itself.
func ConfigFromEnv() Options {
	o := Options{
		Key:           firstNonEmpty(os.Getenv("SDF_RECALL_API_KEY"), os.Getenv("TOKENROUTER_API_KEY")),
		Model:         os.Getenv("SDF_RECALL_MODEL"),
		OpenAIBase:    firstNonEmpty(os.Getenv("SDF_RECALL_OPENAI_BASE_URL"), os.Getenv("SDF_RECALL_BASE_URL")),
		AnthropicBase: os.Getenv("SDF_RECALL_ANTHROPIC_BASE_URL"),
		SDFBin:        os.Getenv("SDF_BIN"),
		SkillDir:      os.Getenv("SDF_RECALL_SKILL"),
		OutDir:        os.Getenv("SDF_RECALL_OUT"),
	}
	if names := splitList(os.Getenv("SDF_RECALL_SCENARIOS")); len(names) > 0 {
		o.FixtureNames = names
	}
	if paths := splitList(os.Getenv("SDF_RECALL_MERGE")); len(paths) > 0 {
		o.Merge = paths
	}
	if n, err := strconv.Atoi(os.Getenv("SDF_RECALL_K")); err == nil && n > 0 {
		o.K = n
	}
	if n, err := strconv.Atoi(os.Getenv("SDF_RECALL_PARALLEL")); err == nil && n > 0 {
		o.Parallel = n
	}
	if n, err := strconv.Atoi(os.Getenv("SDF_RECALL_MAX_TURNS")); err == nil && n > 0 {
		o.MaxTurns = n
	}
	if n, err := strconv.Atoi(os.Getenv("SDF_RECALL_MAX_TOKENS")); err == nil && n > 0 {
		o.MaxTokens = n
	}
	if n, err := strconv.Atoi(os.Getenv("SDF_RECALL_RETRIES")); err == nil && n > 0 {
		o.Retries = n
	}
	if d, err := time.ParseDuration(os.Getenv("SDF_RECALL_HTTP_TIMEOUT")); err == nil && d > 0 {
		o.HTTPTimeout = d
	}
	if d, err := time.ParseDuration(os.Getenv("SDF_RECALL_RUN_TIMEOUT")); err == nil && d > 0 {
		o.RunTimeout = d
	}
	if os.Getenv("SDF_RECALL_NO_INSTALL") == "1" {
		o.Install = false
	}
	if os.Getenv("SDF_RECALL_JUDGE") == "1" {
		o.Judge = true
	}
	o.JudgeProvider = os.Getenv("SDF_RECALL_JUDGE_PROVIDER")
	o.JudgeModel = os.Getenv("SDF_RECALL_JUDGE_MODEL")
	o.JudgeBaseURL = os.Getenv("SDF_RECALL_JUDGE_BASE_URL")
	o.JudgeKeyEnv = os.Getenv("SDF_RECALL_JUDGE_KEY_ENV")
	o.JudgeCache = os.Getenv("SDF_RECALL_JUDGE_CACHE")
	o.JudgeCases = os.Getenv("SDF_RECALL_JUDGE_CASES")
	if paths := splitList(os.Getenv("SDF_RECALL_COMPARE")); len(paths) > 0 {
		o.Compare = paths
	}
	return o
}

func (o Options) withDefaults() Options {
	if o.Model == "" {
		o.Model = defaultModel
	}
	if o.OpenAIBase == "" {
		o.OpenAIBase = defaultOpenAI
	}
	if o.AnthropicBase == "" {
		o.AnthropicBase = defaultAnthropic
	}
	if o.K == 0 {
		o.K = defaultK
	}
	if o.Parallel == 0 {
		o.Parallel = defaultParallel
	}
	if o.MaxTurns == 0 {
		o.MaxTurns = defaultMaxTurns
	}
	if o.MaxTokens == 0 {
		o.MaxTokens = defaultMaxTokens
	}
	if o.Retries == 0 {
		o.Retries = defaultRetries
	}
	if o.HTTPTimeout == 0 {
		o.HTTPTimeout = defaultHTTPTimeout
	}
	if o.RunTimeout == 0 {
		o.RunTimeout = defaultRunTimeout
	}
	if o.Backoff == nil {
		o.Backoff = defaultBackoff
	}
	o.OpenAIBase = strings.TrimRight(o.OpenAIBase, "/")
	o.AnthropicBase = strings.TrimRight(o.AnthropicBase, "/")
	o.Key = strings.TrimSpace(o.Key)
	if o.JudgeKeyEnv == "" {
		o.JudgeKeyEnv = judge.DefaultKeyEnv
	}
	if o.Judge || o.JudgeCases != "" || o.ProposeSessions != "" {
		if o.JudgeProvider == "" {
			o.JudgeProvider = "openai"
		}
		if o.JudgeModel == "" {
			o.JudgeModel = judge.DefaultModel
		}
		if o.JudgeBaseURL == "" {
			o.JudgeBaseURL = judge.DefaultOpenAIBase
			if o.JudgeProvider == "anthropic" {
				o.JudgeBaseURL = judge.DefaultAnthropicBase
			}
		}
		o.JudgeBaseURL = strings.TrimRight(o.JudgeBaseURL, "/")
	}
	return o
}

// validateBase rejects an http URL whose host is not a loopback address.
// https is left to the provider. Tests use http://127.0.0.1.
func validateBase(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("base URL %q is not an http(s) URL", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("base URL %q uses http to a non-loopback host", raw)
}

func defaultBackoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 5 {
		attempt = 5
	}
	d := 200 * time.Millisecond << attempt
	if d > 5*time.Second {
		return 5 * time.Second
	}
	return d
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
