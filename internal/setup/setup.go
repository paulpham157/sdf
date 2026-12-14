// Package setup prints or writes the local OTLP configuration for one agent.
//
// Claude Code variables and the user settings file are documented at
// https://code.claude.com/docs/en/monitoring-usage
// A repository .claude/settings.json cannot turn the exporters on.
//
// Codex reads [otel] from $CODEX_HOME/config.toml (default ~/.codex/config.toml),
// not from a project .codex/config.toml:
// https://developers.openai.com/codex/config-reference
// https://github.com/openai/codex/blob/main/codex-rs/otel/README.md
//
// Pi has no built-in OTLP exporter. pi-otel 0.3.0 reads .pi/settings.json in
// the project and ~/.pi/agent/settings.json, then OTEL_* and PI_OTEL_* env.
// Its default protocol is grpc at 127.0.0.1:4317, which needs sdf-server.
// sdf serve does not listen for gRPC. This setup uses http/json on the
// receiver's HTTP port.
// https://github.com/NikiforovAll/pi-otel
//
// Grok Build exports metrics and logs (no traces) when GROK_EXTERNAL_OTEL=1
// and an OTLP exporter is set. The user config is $GROK_HOME/config.toml
// (default ~/.grok/config.toml). A project .grok/config.toml cannot set
// otel_*. Env vars win over that file. A signed-in grok 1.0.92 exported
// from the [telemetry] table alone (2026-11-23). One later run, a custom
// model and no xAI login, exported 18 logs and 62 metrics and no traces
// once GROK_EXTERNAL_OTEL, OTEL_LOGS_EXPORTER, and OTEL_METRICS_EXPORTER
// were set. Also checked with 2.0.13 (Cursor login, 2026-12-07): the
// external stream was logs and metrics only, cost.usage and
// cost_usd_micros were absent (sdf computes cost), and no internal
// spans arrived. sdf init grok prints two exports for that separate
// pipeline and does not write them. Checked against the xAI monitoring
// guide, grok 1.0.92 on 2026-11-23, and 2.0.13.
// https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md
package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/skills"

	"github.com/BurntSushi/toml"
)

// Endpoint is the local sdf serve address the agent should use.
type Endpoint struct {
	Host     string
	HTTPPort int
	GRPCPort int
}

// Request is one init invocation.
type Request struct {
	Agent     string
	Home      string
	CodexHome string
	// GrokHome is $GROK_HOME, or ~/.grok when that variable is unset.
	GrokHome   string
	ProjectDir string
	Endpoint   Endpoint
	Write      bool
	Install    bool
	// Global writes Pi's ~/.pi/agent/settings.json instead of .pi/settings.json.
	// It applies only to pi. Project settings stay untouched.
	Global bool
	// Content turns the agent's own export of prompt, response, and tool
	// text on. Off, a fresh init still writes those gates off (Claude omits
	// them). A later init without Content does not turn a gate back off.
	// Pi has no content gate. Content does not change what sdf stores.
	Content bool
	// RunInstall replaces `pi install` in tests. Nil runs pi on PATH.
	RunInstall func(ctx context.Context) (string, error)
	// Backup records every file this request changes. Nil begins a run on
	// the backup journal under Home and closes it before returning.
	Backup *backup.Run
}

// Result is the text to print. Wrote is true when a file changed.
type Result struct {
	Text  string
	Wrote bool
}

// initLabel names what one init request configures: the agent and the
// absolute path of the first file it is asked to write. Run labels its
// backup set with it, and Rollback takes the newest set with the same label,
// whichever files that set turned out to change.
func initLabel(req Request) (string, error) {
	files, err := rollbackFiles(req)
	if err != nil {
		return "", err
	}
	path, err := filepath.Abs(files[0].path)
	if err != nil {
		return "", err
	}
	agent := req.Agent
	if agent == "qwen-code" {
		agent = "qwen"
	}
	return "init:" + agent + ":" + path, nil
}

// Run prints the agent setup. It writes files only when Request.Write is set,
// and every file it changes is backed up in Request.Backup first.
func Run(req Request) (res Result, err error) {
	if err := normalize(&req); err != nil {
		return Result{}, err
	}
	if msg, ok := RemovedSupportError(req.Agent); ok {
		return Result{}, errors.New(msg)
	}
	run, done, err := beginRun(req.Backup, req.Home, "init "+req.Agent+" --write")
	if err != nil {
		return Result{}, err
	}
	defer func() { err = done(err) }()
	req.Backup = run
	if req.Write {
		label, err := initLabel(req)
		if err != nil {
			return Result{}, err
		}
		run.SetLabel(label)
	}
	mark := run.Mark()
	res, err = runAgent(req)
	finishedWrite := res.Text != ""
	if err != nil && !finishedWrite {
		err = undoStep(run, mark, err)
	}
	if res.Text != "" && !strings.HasSuffix(res.Text, "\n") {
		res.Text += "\n"
	}
	if err == nil {
		skill, skillErr := installDecisionSkill(req)
		res.Text += skill
		if skillErr != nil {
			err = skillErr
		}
	}
	if req.Content && res.Text != "" {
		if !strings.HasSuffix(res.Text, "\n") {
			res.Text += "\n"
		}
		res.Text += contentOptInNote
	}
	return res, err
}

// contentOptInNote is printed whenever --content is set. The daemon still
// drops the text unless it was started with --store-content, and the agent
// process has to be started again. serve.json is not edited and the daemon
// is not restarted.
const contentOptInNote = "sdf still drops prompt, response, and tool text unless the daemon was started with --store-content. This command does not edit serve.json and does not restart the daemon. Restart the agent process before these settings apply.\n"

// decisionSkill is the directory name copied from the embedded skill.
const decisionSkill = "sdf-decisions"

// skillDir returns the personal skill directory for agent, or "" when this
// repo records none. Pi's directory is ~/.pi/agent/skills, the same personal
// path the recall live adapter writes. Qwen uses ~/.qwen/skills under
// Request.Home. QWEN_HOME is the settings directory and is not a skill path.
// Codex uses ~/.agents/skills, not ~/.codex/skills.
func skillDir(req Request) string {
	switch req.Agent {
	case "claude-code":
		return filepath.Join(req.Home, ".claude", "skills")
	case "codex":
		return filepath.Join(req.Home, ".agents", "skills")
	case "qwen", "qwen-code":
		return filepath.Join(req.Home, ".qwen", "skills")
	case "pi":
		return filepath.Join(req.Home, ".pi", "agent", "skills")
	case "grok":
		return filepath.Join(req.GrokHome, "skills")
	default:
		return ""
	}
}

// installDecisionSkill copies skills/sdf-decisions into the agent's personal
// skill directory when --write is set. An existing destination is left as it
// is. Print mode names the path and creates nothing. Result.Wrote stays the
// agent's own config write.
func installDecisionSkill(req Request) (string, error) {
	dir := skillDir(req)
	if dir == "" {
		return "", nil
	}
	dest := filepath.Join(dir, decisionSkill)
	if !req.Write {
		return "not written (pass --write to copy " + decisionSkill + " to " + dest + ")\n", nil
	}
	_, err := os.Lstat(dest)
	if err == nil {
		if err := recordSkillUse(req.Backup, dest); err != nil {
			return "", err
		}
		return "kept " + dest + "\n", nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	mark := req.Backup.Mark()
	if err := copyEmbeddedSkill(req.Backup, dest); err != nil {
		return "", undoStep(req.Backup, mark, err)
	}
	return "wrote " + dest + "\n", nil
}

// recordSkillUse remembers each file of a skill copy this command kept.
// The set that created those files then leaves them in place while this
// set is still in effect.
func recordSkillUse(run *backup.Run, dest string) error {
	var targets []string
	err := filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		target, err := backup.ResolveTarget(abs)
		if err != nil {
			return err
		}
		targets = append(targets, target)
		return nil
	})
	if err != nil {
		return err
	}
	return run.Use(targets...)
}

// copyEmbeddedSkill writes the embedded sdf-decisions tree onto dest, which
// must not exist. Every file is a regular file. scripts/brief and
// scripts/check are executable. go:embed does not keep that bit.
func copyEmbeddedSkill(run *backup.Run, dest string) error {
	sub, err := fs.Sub(skills.Decisions, decisionSkill)
	if err != nil {
		return err
	}
	return fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		mode := os.FileMode(0o600)
		if decisionSkillExecutable(path) {
			mode = 0o700
		}
		data, err := fs.ReadFile(sub, path)
		if err != nil {
			return err
		}
		_, err = run.Write(backup.Write{Path: filepath.Join(dest, filepath.FromSlash(path)), Body: data, Mode: mode})
		return err
	})
}

func decisionSkillExecutable(path string) bool {
	switch path {
	case "scripts/brief", "scripts/check":
		return true
	default:
		return false
	}
}

func runAgent(req Request) (Result, error) {
	switch req.Agent {
	case "claude-code":
		return claude(req)
	case "codex":
		return codex(req)
	case "qwen", "qwen-code":
		return qwen(req)
	case "pi":
		return pi(req)
	case "grok":
		return grok(req)
	default:
		return Result{}, fmt.Errorf("unknown agent %q (%s)", req.Agent, knownAgentsHint())
	}
}

func normalize(req *Request) error {
	if req.Install && req.Agent != "pi" && req.Agent != "" {
		return errors.New("--install applies to pi")
	}
	if req.Global && req.Agent != "pi" {
		return errors.New("--global applies to pi")
	}
	if req.Content && req.Agent == "pi" {
		return errors.New("--content does not apply to pi")
	}
	if req.Endpoint.Host == "" {
		req.Endpoint.Host = "127.0.0.1"
	}
	if req.Endpoint.HTTPPort == 0 {
		req.Endpoint.HTTPPort = 4318
	}
	if req.Endpoint.GRPCPort == 0 {
		req.Endpoint.GRPCPort = 4317
	}
	if err := checkEndpoint(&req.Endpoint); err != nil {
		return err
	}
	if req.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		req.Home = home
	}
	if req.CodexHome == "" {
		if env := os.Getenv("CODEX_HOME"); env != "" {
			req.CodexHome = env
		} else {
			req.CodexHome = filepath.Join(req.Home, ".codex")
		}
	}
	if req.GrokHome == "" {
		if env := os.Getenv("GROK_HOME"); env != "" {
			req.GrokHome = env
		} else {
			req.GrokHome = filepath.Join(req.Home, ".grok")
		}
	}
	if req.ProjectDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		req.ProjectDir = wd
	}
	return nil
}

func claude(req Request) (Result, error) {
	env := claudeEnv(req.Endpoint, req.Content)
	path := filepath.Join(req.Home, ".claude", "settings.json")
	var b strings.Builder
	fmt.Fprintf(&b, "Claude Code telemetry is off until CLAUDE_CODE_ENABLE_TELEMETRY=1.\n")
	fmt.Fprintf(&b, "Set these in the shell that launches claude, or in %s under env.\n", path)
	fmt.Fprintf(&b, "A repository .claude/settings.json cannot turn these exporters on.\n")
	fmt.Fprintf(&b, "Docs: https://code.claude.com/docs/en/monitoring-usage\n\n")
	order := claudeOrder
	if req.Content {
		order = append(append([]string{}, claudeOrder...), claudeContentVars...)
	}
	for _, key := range order {
		fmt.Fprintf(&b, "export %s\n", quoteEndpointLine(key+"="+env[key]))
	}
	merge := func(root map[string]any) (bool, error) {
		envChanged, err := mergeStringMap(root, "env", env)
		if err != nil {
			return false, err
		}
		hooksChanged, err := mergeInitHooks(root, "claude-code", claudeHooks(sessionsURL(req.Endpoint)))
		if err != nil {
			return false, err
		}
		return envChanged || hooksChanged, nil
	}
	status, err := mergeJSON(req.Backup, path, req.Write, merge)
	if err != nil {
		return Result{}, err
	}
	if !req.Write {
		envShape := map[string]any{}
		for key, value := range env {
			envShape[key] = value
		}
		status = previewJSON(path, merge, map[string]any{"env": envShape, "hooks": claudeHooks(sessionsURL(req.Endpoint))})
	}
	b.WriteString("\n")
	b.WriteString(status)
	b.WriteString(hookTokenNoteFor(req.Endpoint))
	b.WriteString(decisionBriefStoreNote())
	return Result{Text: b.String(), Wrote: strings.HasPrefix(status, "wrote ")}, nil
}

var claudeOrder = []string{
	"CLAUDE_CODE_ENABLE_TELEMETRY",
	"CLAUDE_CODE_ENHANCED_TELEMETRY_BETA",
	"OTEL_TRACES_EXPORTER",
	"OTEL_METRICS_EXPORTER",
	"OTEL_LOGS_EXPORTER",
	"OTEL_EXPORTER_OTLP_PROTOCOL",
	"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
	"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
	"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
	"OTEL_METRIC_EXPORT_INTERVAL",
	"OTEL_LOGS_EXPORT_INTERVAL",
	"OTEL_TRACES_EXPORT_INTERVAL",
}

// claudeContentVars are the Claude Code gates for prompt text, tool
// arguments, and tool output. The monitoring doc's example value is "1"
// (https://code.claude.com/docs/en/monitoring-usage). Unset, assistant
// response text follows OTEL_LOG_USER_PROMPTS, so that variable is not set
// on its own. Without --content the three are omitted, which leaves them off.
var claudeContentVars = []string{
	"OTEL_LOG_USER_PROMPTS",
	"OTEL_LOG_TOOL_DETAILS",
	"OTEL_LOG_TOOL_CONTENT",
}

func claudeEnv(ep Endpoint, content bool) map[string]string {
	base := ep.base()
	env := map[string]string{
		"CLAUDE_CODE_ENABLE_TELEMETRY":        "1",
		"CLAUDE_CODE_ENHANCED_TELEMETRY_BETA": "1",
		"OTEL_TRACES_EXPORTER":                "otlp",
		"OTEL_METRICS_EXPORTER":               "otlp",
		"OTEL_LOGS_EXPORTER":                  "otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL":         "http/protobuf",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT":  base + "/v1/traces",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": base + "/v1/metrics",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":    base + "/v1/logs",
		"OTEL_METRIC_EXPORT_INTERVAL":         "10000",
		"OTEL_LOGS_EXPORT_INTERVAL":           "5000",
		"OTEL_TRACES_EXPORT_INTERVAL":         "5000",
	}
	if content {
		for _, key := range claudeContentVars {
			env[key] = "1"
		}
	}
	return env
}

func codex(req Request) (Result, error) {
	path := filepath.Join(req.CodexHome, "config.toml")
	block := codexBlock(req.Endpoint, req.Content)
	var b strings.Builder
	fmt.Fprintf(&b, "Codex does not read OTEL_*. Put this [otel] table in %s.\n", path)
	fmt.Fprintf(&b, "A project .codex/config.toml cannot set otel.\n")
	fmt.Fprintf(&b, "Docs: https://developers.openai.com/codex/config-reference\n")
	fmt.Fprintf(&b, "https://github.com/openai/codex/blob/main/codex-rs/otel/README.md\n\n")
	b.WriteString(block)
	hooks := filepath.Join(req.CodexHome, "hooks.json")
	hookURL := sessionsURL(req.Endpoint)
	if !req.Write {
		if req.Content {
			b.WriteString("\nnot written (pass --write to set log_user_prompt = true in " + path + ", including an existing [otel] table)\n")
		} else {
			b.WriteString("\nnot written (pass --write to append this block; an existing [otel] table is left unchanged)\n")
		}
		b.WriteString(codexHookPreview(hooks, hookURL))
		b.WriteString(decisionBriefStoreNote())
		return Result{Text: b.String()}, nil
	}
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return Result{}, readErr(path, err)
	}
	// An existing [otel] table is left alone, but the session hook is still
	// merged: a user who set up [otel] by hand would otherwise get no hook.
	// --content is the exception: it sets log_user_prompt = true inside
	// that table and leaves every other key as it is.
	if hasOtelTable(string(existing)) && req.Content {
		if err := checkAllWritable(path, hooks); err != nil {
			return Result{}, err
		}
		if err := codexHookCheck(hooks, hookURL); err != nil {
			return Result{}, err
		}
		updated, err := setTableBools(existing, "otel", []string{"log_user_prompt"}, true)
		if err != nil {
			return Result{}, fmt.Errorf("%s: %w; it was not changed", path, err)
		}
		configWrote := false
		if bytes.Equal(updated, existing) {
			b.WriteString("\n" + path + " already has these values\n")
		} else {
			status, err := replaceFile(req.Backup, path, updated, 0o600)
			if err != nil {
				return Result{}, err
			}
			b.WriteString("\n")
			b.WriteString(status)
			configWrote = true
		}
		hookStatus, err := codexHookFile(req.Backup, hooks, hookURL)
		if err != nil {
			return Result{}, err
		}
		b.WriteString(hookStatus)
		b.WriteString(hookTokenNoteFor(req.Endpoint))
		b.WriteString(decisionBriefStoreNote())
		return Result{Text: b.String(), Wrote: configWrote || strings.HasPrefix(hookStatus, "wrote ")}, nil
	}
	if hasOtelTable(string(existing)) {
		if err := checkAllWritable(hooks); err != nil {
			return Result{}, err
		}
		b.WriteString("\nnot written: " + path + " already has an [otel] table; it was not changed\n")
		hookStatus, err := codexHookFile(req.Backup, hooks, hookURL)
		if err != nil {
			return Result{}, err
		}
		b.WriteString(hookStatus)
		b.WriteString(hookTokenNoteFor(req.Endpoint))
		b.WriteString(decisionBriefStoreNote())
		return Result{Text: b.String(), Wrote: strings.HasPrefix(hookStatus, "wrote ")}, nil
	}
	if err := checkAllWritable(path, hooks); err != nil {
		return Result{}, err
	}
	var body []byte
	if len(bytes.TrimSpace(existing)) == 0 {
		body = []byte(block)
	} else {
		body = existing
		if !bytes.HasSuffix(body, []byte("\n")) {
			body = append(body, '\n')
		}
		body = append(body, '\n')
		body = append(body, []byte(block)...)
		if _, err := tomlHasKey(existing, "otel"); err != nil {
			return Result{}, fmt.Errorf("%s is not valid TOML (%v); Codex cannot load it either. Fix it and rerun; it was not changed", path, err)
		}
		if _, err := tomlHasKey(body, "otel"); err != nil {
			return Result{}, fmt.Errorf("%s: appending the [otel] table would not be valid TOML (%v); add the printed keys by hand; it was not changed", path, err)
		}
	}
	// Plan the hooks.json merge before config.toml is touched, so a corrupt
	// or refused hooks.json (null, not an object) leaves both files as they
	// were instead of [otel] written and the hook missing.
	if err := codexHookCheck(hooks, hookURL); err != nil {
		return Result{}, err
	}
	status, err := replaceFile(req.Backup, path, body, 0o600)
	if err != nil {
		return Result{}, err
	}
	b.WriteString("\n")
	b.WriteString(status)
	hookStatus, err := codexHookFile(req.Backup, hooks, hookURL)
	if err != nil {
		return Result{}, err
	}
	b.WriteString(hookStatus)
	b.WriteString(hookTokenNoteFor(req.Endpoint))
	b.WriteString(decisionBriefStoreNote())
	return Result{Text: b.String(), Wrote: true}, nil
}

func codexBlock(ep Endpoint, content bool) string {
	base := ep.base()
	prompt := "false"
	if content {
		prompt = "true"
	}
	return strings.TrimSpace(fmt.Sprintf(`
# Codex reads [otel] from $CODEX_HOME/config.toml, not from a project config.
# https://developers.openai.com/codex/config-reference
[otel]
environment = "dev"
log_user_prompt = %s
exporter = { otlp-http = { endpoint = "%s/v1/logs", protocol = "binary" } }
trace_exporter = { otlp-http = { endpoint = "%s/v1/traces", protocol = "binary" } }
metrics_exporter = { otlp-http = { endpoint = "%s/v1/metrics", protocol = "binary" } }
`, prompt, base, base, base)) + "\n"
}

// hasOtelTable reports whether config.toml sets the top-level otel key in
// any TOML form ([otel], [ otel ], ["otel"], [otel.sub], inline
// otel = {...}, dotted otel.x = ...), the same parse as grokHasTelemetry.
// A file that does not parse reports false; codex refuses it before writing.
func hasOtelTable(text string) bool {
	has, err := tomlHasKey([]byte(text), "otel")
	return err == nil && has
}

func pi(req Request) (Result, error) {
	path := filepath.Join(req.ProjectDir, ".pi", "settings.json")
	global := filepath.Join(req.Home, ".pi", "agent", "settings.json")
	target := path
	if req.Global {
		target = global
	}
	otel := piOtel(req.Endpoint)
	var b strings.Builder
	fmt.Fprintf(&b, "Pi does not export OTLP. Install the community extension pi-otel (the setup checked here is 0.3.0):\n\n")
	fmt.Fprintf(&b, "pi install npm:pi-otel\n\n")
	fmt.Fprintf(&b, "pi-otel defaults to grpc at http://127.0.0.1:4317, which needs sdf-server. sdf serve does not listen for gRPC.\n")
	fmt.Fprintf(&b, "The variables below select http/json on the HTTP receiver instead.\n")
	fmt.Fprintf(&b, "Metrics and logs are off unless PI_OTEL_METRICS and PI_OTEL_LOGS are set.\n")
	fmt.Fprintf(&b, "Project config is %s. Global config is %s. pi-otel reads the project file first, then the global file. Environment overrides both.\n", path, global)
	if req.Global {
		fmt.Fprintf(&b, "--write --global updates %s and does not change the project file.\n", global)
	} else {
		fmt.Fprintf(&b, "--write updates %s. Pass --global to update %s instead.\n", path, global)
	}
	fmt.Fprintf(&b, "https://github.com/NikiforovAll/pi-otel\n\n")
	fmt.Fprintf(&b, "export OTEL_EXPORTER_OTLP_ENDPOINT=%s\n", shQuote(req.Endpoint.base()))
	fmt.Fprintf(&b, "export OTEL_EXPORTER_OTLP_PROTOCOL=http/json\n")
	fmt.Fprintf(&b, "export PI_OTEL_METRICS=1\n")
	fmt.Fprintf(&b, "export PI_OTEL_LOGS=1\n")
	fmt.Fprintf(&b, "export PI_OTEL_SPAN_NAMING=genai\n\n")
	piDir := filepath.Join(req.ProjectDir, ".pi", "extensions")
	if req.Global {
		piDir = filepath.Join(req.Home, ".pi", "agent", "extensions")
	}
	extension := filepath.Join(piDir, "sdf-session.js")
	if req.Write {
		if err := checkAllWritable(target, extension); err != nil {
			return Result{}, err
		}
	}
	merge := func(root map[string]any) (bool, error) {
		return mergeAnyMap(root, "otel", otel)
	}
	status, err := mergeJSON(req.Backup, target, req.Write, merge)
	if err != nil {
		return Result{}, err
	}
	if !req.Write {
		status = previewJSON(target, merge, map[string]any{"otel": piOtel(req.Endpoint)})
	}
	b.WriteString(status)
	extStatus, err := writeBytes(req.Backup, extension, []byte(piExtension(sessionsURL(req.Endpoint))), req.Write)
	if err != nil {
		// settings.json was written; the extension was not. Run undoes the
		// settings file this run wrote.
		return Result{}, err
	}
	b.WriteString(extStatus)
	b.WriteString(hookTokenNoteFor(req.Endpoint))
	if req.Install {
		out, err := runPiInstall(req)
		b.WriteString("\n")
		b.WriteString(out)
		if err != nil {
			return Result{Text: b.String(), Wrote: strings.HasPrefix(status, "wrote ")}, err
		}
	} else {
		b.WriteString("\npi install was not run (pass --install)\n")
	}
	return Result{Text: b.String(), Wrote: strings.HasPrefix(status, "wrote ")}, nil
}

func grok(req Request) (Result, error) {
	path := filepath.Join(req.GrokHome, "config.toml")
	hookPath := filepath.Join(req.GrokHome, "hooks", "sdf-session.json")
	block := grokBlock(req.Endpoint, req.Content)
	var b strings.Builder
	fmt.Fprintf(&b, "Grok Build's external stream exports metrics and logs, not traces.\n")
	fmt.Fprintf(&b, "Internal spans are a separate pipeline.\n")
	fmt.Fprintf(&b, "Set these in the shell that launches grok.\n")
	fmt.Fprintf(&b, "Spans may still not arrive on a Cursor login.\n")
	fmt.Fprintf(&b, "One run with a custom model and no xAI login exported 18 logs and 62 metrics, and no traces, once GROK_EXTERNAL_OTEL=1, OTEL_LOGS_EXPORTER=otlp, and OTEL_METRICS_EXPORTER=otlp were set.\n")
	fmt.Fprintf(&b, "A project .grok/config.toml cannot set otel_*. Environment variables win over config.toml.\n")
	fmt.Fprintf(&b, "Checked against grok 1.0.92 on 2026-11-23, and that custom-model run. Also checked with 2.0.13 (Cursor login): cost.usage and cost_usd_micros were absent, so sdf computes cost, and no internal spans arrived. The schema is grok_code.schema.version v1 (alpha).\n")
	fmt.Fprintf(&b, "https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md\n\n")
	for _, line := range grokEnv(req.Endpoint) {
		fmt.Fprintf(&b, "export %s\n", quoteEndpointLine(line))
	}
	b.WriteString("\nIf sdf serve has a token, also export this. A literal space after Bearer always works:\n")
	b.WriteString(`export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $SDF_OTLP_TOKEN"` + "\n")
	b.WriteString("config.toml has no headers key; the token stays in the environment.\n\n")
	b.WriteString("Internal spans use these two variables, not the OTEL_EXPORTER_OTLP_* lines above.\n")
	if !loopbackURL(req.Endpoint.base()) {
		b.WriteString("warning: internal spans also send x-userid, x-teamid, and x-grok-client-version.\n")
	}
	fmt.Fprintf(&b, "export %s\n", quoteEndpointLine("GROK_INTERNAL_OTLP_TRACES_ENDPOINT="+grokTracesURL(req.Endpoint)))
	b.WriteString(grokInternalHeadersExport + "\n\n")
	b.WriteString(block)
	b.WriteString("\n")
	// An OTEL_LOG_* value in this shell wins over the file. Without
	// --content that is a warning, because the file pins the gates off.
	// With --content the file is being turned on, so a matching env value
	// is not a reason to unset it.
	if !req.Content {
		for _, gate := range grokContentGates {
			if v := os.Getenv(gate); grokEnvTrue(v) {
				b.WriteString(grokGateWarning(gate, strings.TrimSpace(v)))
			}
		}
	}
	if !req.Write {
		if req.Content {
			fmt.Fprintf(&b, "not written (pass --write to set the content gates to true in %s, including an existing [telemetry] table)\n", path)
		} else {
			fmt.Fprintf(&b, "not written (pass --write to append this block to %s; an existing [telemetry] table is left unchanged)\n", path)
		}
		fmt.Fprintf(&b, "not written (pass --write to install %s)\n", hookPath)
		b.WriteString(grokBriefNote)
		return Result{Text: b.String()}, nil
	}
	configStatus, configWrote, err := writeGrokConfig(req.Backup, path, hookPath, block, req.Content)
	if err != nil {
		return Result{}, err
	}
	b.WriteString(configStatus)
	// writeBytes replaces sdf-session.json, including a file an older sdf
	// wrote. The new file has one SessionStart open, one SessionEnd, one
	// PreToolUse decision brief, one PostToolUse settle, one PostCompact
	// clear, and one Stop.
	hookStatus, err := writeBytes(req.Backup, hookPath, []byte(grokHooks(sessionsURL(req.Endpoint))), true)
	if err != nil {
		return Result{}, err
	}
	b.WriteString(hookStatus)
	b.WriteString(hookTokenNoteFor(req.Endpoint))
	b.WriteString(grokBriefNote)
	return Result{Text: b.String(), Wrote: configWrote || strings.HasPrefix(hookStatus, "wrote ")}, nil
}

// grokBriefNote tells the user what the Grok brief hook reads and when it
// injects. Claude and Codex use decisionBriefStoreNote; Grok changes to the
// session directory on the event before it reads the store, and it waits
// until a tool call finishes.
const grokBriefNote = "The decision brief hook changes to the session directory on the hook event and reads sdf-telemetry.sqlite there when that file exists; otherwise it reads ~/.sdf/data/sdf-telemetry.sqlite, the same default as sdf serve. SDF_DB overrides. It injects that brief after the first tool call finishes. A denied or rejected call tries again on the next call. Compact delivers the brief again. Resume does not, because the resumed history still holds it. A session that never calls a tool does not see it.\n"

// hookTokenNote follows a written session hook. The hook reads the token
// when it runs; init never copies it into the file.
const hookTokenNote = "If sdf serve requires a token, the session hook sends it when SDF_OTLP_TOKEN or SDF_OTLP_TOKEN_FILE is set where the agent starts; the token is not written to the hook.\n"

// hookTokenNoteFor is hookTokenNote for an endpoint the session hook can
// post to. sdf hook emit posts only to the literal hosts 127.0.0.1 and [::1]
// (sessionsURL rewrites localhost and any 127/8 address to 127.0.0.1), so for
// any other host the hook sends nothing, event or token, and the note says so.
func hookTokenNoteFor(ep Endpoint) string {
	if literalLoopbackHost(sessionsHost(ep.Host)) {
		return hookTokenNote
	}
	return "The session hook sends nothing to " + ep.Host + ": sdf hook emit posts only to the literal hosts 127.0.0.1 and [::1] over plain HTTP, so this hook sends no session event and no token. Use --host 127.0.0.1, or leave --host off.\n"
}

// grokContentGates are the environment variables that put prompt text,
// responses, tool metadata, or tool bodies on Grok's external stream. All are
// off by default (24-monitoring-usage.md, "Environment variables"), and the
// [telemetry] table sdf writes pins all four off; a set variable wins over
// the file, so init warns about each one that turns a gate on.
var grokContentGates = []string{"OTEL_LOG_USER_PROMPTS", "OTEL_LOG_ASSISTANT_RESPONSES", "OTEL_LOG_TOOL_DETAILS", "OTEL_LOG_TOOL_CONTENT"}

// grokEnvTrue is Grok's env_bool: trimmed and lowercased, 1/true/yes/on
// is on, 0/false/no/off/"" is off, and any other value is ignored, so the
// config file (pinned false) applies. Used for the OTEL_LOG_* gates
// (xai-grok-telemetry/src/external/config.rs at grok-build 2bdd1d6) and
// for GROK_EXTERNAL_OTEL (2.0.13 also turns the stream on for yes, on,
// and any case; live check 2026-12-07).
func grokEnvTrue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// grokGateWarning is the warning for one gate env var that Grok reads as on.
func grokGateWarning(gate, value string) string {
	if gate == "OTEL_LOG_TOOL_DETAILS" {
		return fmt.Sprintf("warning: %s=%s in this shell overrides otel_log_tool_details = false: Grok exports tool metadata (a 4 KB tool_parameters preview, full file paths, verbatim MCP/skill/plugin names), not bodies. sdf does not need it for Grok (the session hook supplies the working directory); unset it for grok if you set it for Claude Code's commit linking\n", gate, value)
	}
	return fmt.Sprintf("warning: %s=%s in this shell exports content to the collector and overrides the pinned config; unset it to keep prompts and bodies out of sdf\n", gate, value)
}

// quoteEndpointLine shQuotes the value of a KEY=VALUE line whose key names
// an OTLP endpoint, the one value built from --host and --port. checkEndpoint
// already keeps the host inert; quoting the printed line as well matches the
// files sdf writes for a line meant to be pasted into a shell. Constant
// values (1, otlp, http/json) are printed as they are.
func quoteEndpointLine(line string) string {
	key, value, ok := strings.Cut(line, "=")
	if !ok || !strings.HasSuffix(key, "_ENDPOINT") {
		return line
	}
	return key + "=" + shQuote(value)
}

func grokEnv(ep Endpoint) []string {
	return []string{
		"GROK_EXTERNAL_OTEL=1",
		"OTEL_METRICS_EXPORTER=otlp",
		"OTEL_LOGS_EXPORTER=otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT=" + ep.base(),
	}
}

// grokLogKeys are the [telemetry] gates for prompt text, responses, tool
// metadata, and tool bodies. otel_log_assistant_responses follows
// otel_log_user_prompts when it is absent, so a fresh init writes all four.
var grokLogKeys = []string{
	"otel_log_user_prompts",
	"otel_log_assistant_responses",
	"otel_log_tool_details",
	"otel_log_tool_content",
}

func grokBlock(ep Endpoint, content bool) string {
	gate := "false"
	gateNote := `# Content and detail gates, pinned off. Grok's defaults are off too, but
# otel_log_assistant_responses follows otel_log_user_prompts when unset, so
# all four are written explicitly. An OTEL_LOG_* env var still wins.`
	if content {
		gate = "true"
		gateNote = `# Content and detail gates, turned on by sdf init grok --content.
# otel_log_assistant_responses follows otel_log_user_prompts when unset, so
# all four are written explicitly. An OTEL_LOG_* env var still wins.`
	}
	return strings.TrimSpace(fmt.Sprintf(`
# Grok reads [telemetry] from $GROK_HOME/config.toml (default ~/.grok/config.toml).
# A project .grok/config.toml cannot set otel_*. Env vars win over this file.
# https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/24-monitoring-usage.md
[telemetry]
otel_enabled = true
otel_metrics_exporter = "otlp"
otel_logs_exporter = "otlp"
otel_protocol = "http/protobuf"
otel_endpoint = "%s"
%s
otel_log_user_prompts = %s
otel_log_assistant_responses = %s
otel_log_tool_details = %s
otel_log_tool_content = %s
`, ep.base(), gateNote, gate, gate, gate, gate)) + "\n"
}

// writeGrokConfig appends block to config.toml unless it already has a
// [telemetry] table. Like the other agents, every file this init writes
// (config.toml and hookPath, the session hook written right after) is
// checked first with checkAllWritable, so a read-only config, a refused
// symlink as root, or an unwritable hooks/ directory fails before anything
// changes; config.toml is then replaced atomically with replaceFile.
func writeGrokConfig(run *backup.Run, path, hookPath, block string, content bool) (string, bool, error) {
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", false, readErr(path, err)
	}
	has, err := grokHasTelemetry(existing)
	if err != nil {
		return "", false, fmt.Errorf("%s is not valid TOML (%v); Grok cannot load it either. Fix it and rerun; it was not changed", path, err)
	}
	if has && content {
		if err := checkAllWritable(path, hookPath); err != nil {
			return "", false, err
		}
		updated, err := setTableBools(existing, "telemetry", grokLogKeys, true)
		if err != nil {
			return "", false, fmt.Errorf("%s: %w; it was not changed", path, err)
		}
		if bytes.Equal(updated, existing) {
			return path + " already has these values\n", false, nil
		}
		status, err := replaceFile(run, path, updated, 0o600)
		if err != nil {
			return "", false, err
		}
		return status, true, nil
	}
	if has {
		if err := checkAllWritable(hookPath); err != nil {
			return "", false, err
		}
		return "not written: " + path + " already has a [telemetry] table (or an inline telemetry = {...}, or dotted telemetry.* keys); it was not changed; add the printed keys to it by hand\n", false, nil
	}
	if err := checkAllWritable(path, hookPath); err != nil {
		return "", false, err
	}
	var body []byte
	if len(bytes.TrimSpace(existing)) == 0 {
		body = []byte(block)
	} else {
		body = existing
		if !bytes.HasSuffix(body, []byte("\n")) {
			body = append(body, '\n')
		}
		body = append(body, '\n')
		body = append(body, []byte(block)...)
	}
	// The appended file must still parse; anything this misses would give
	// Grok a duplicate table, so refuse instead of writing it.
	if _, err := grokHasTelemetry(body); err != nil {
		return "", false, fmt.Errorf("%s: appending the [telemetry] table would not be valid TOML (%v); add the printed keys by hand; it was not changed", path, err)
	}
	status, err := replaceFile(run, path, body, 0o600)
	if err != nil {
		return "", false, err
	}
	return status, true, nil
}

// grokHasTelemetry parses config.toml and reports whether it sets the
// top-level telemetry key in any TOML form: a [telemetry] or [ telemetry ]
// header, a [telemetry.sub] table, an inline telemetry = {...}, dotted
// telemetry.x = ... keys, or a quoted "telemetry" key. A line scan misses
// the last three, and appending a second [telemetry] then makes the file
// fail to parse in Grok (duplicate key). Empty input has no telemetry.
func grokHasTelemetry(body []byte) (bool, error) {
	return tomlHasKey(body, "telemetry")
}

// tomlHasKey parses body as TOML and reports whether it sets the top-level
// key in any form (table header with or without spaces or quotes, sub-table,
// inline table, dotted or quoted key). Empty input has no keys.
func tomlHasKey(body []byte, key string) (bool, error) {
	var doc map[string]any
	if _, err := toml.Decode(string(body), &doc); err != nil {
		return false, err
	}
	_, ok := doc[key]
	return ok, nil
}

// The space after :- is the bearer when SDF_OTLP_TOKEN is unset or empty.
// An empty header would leave the xAI bearer in place.
const grokInternalHeadersExport = `export GROK_INTERNAL_OTLP_HEADERS="Authorization=Bearer ${SDF_OTLP_TOKEN:- }"`

func grokTracesURL(ep Endpoint) string {
	return ep.base() + "/v1/traces"
}

func grokConfigured(req Request) string {
	path := filepath.Join(req.GrokHome, "config.toml")
	want := req.Endpoint.base()
	envHit := grokEnvTrue(os.Getenv("GROK_EXTERNAL_OTEL")) &&
		(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == want || strings.HasPrefix(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), want+"/"))
	body, err := os.ReadFile(path)
	has, parseErr := grokHasTelemetry(body)
	fileHit := err == nil && parseErr == nil && has && strings.Contains(string(body), want)
	line := fmt.Sprintf("grok process env points at %s: %t; %s has [telemetry] pointing at %s: %t\n", want, envHit, path, want, fileHit)
	if fileHit && !grokExporterEnv() {
		line += "config.toml alone may not be enough: set GROK_EXTERNAL_OTEL=1, OTEL_LOGS_EXPORTER=otlp, and OTEL_METRICS_EXPORTER=otlp in the shell that launches grok.\n"
	}
	line += grokInternalSpanReport(req.Endpoint)
	return line
}

func grokInternalSpanReport(ep Endpoint) string {
	url := grokTracesURL(ep)
	endpointSet := os.Getenv("GROK_INTERNAL_OTLP_TRACES_ENDPOINT") == url
	headerSet := strings.TrimSpace(os.Getenv("GROK_INTERNAL_OTLP_HEADERS")) != ""
	return fmt.Sprintf("internal spans: GROK_INTERNAL_OTLP_TRACES_ENDPOINT=%s: %t; GROK_INTERNAL_OTLP_HEADERS set: %t\n", url, endpointSet, headerSet)
}

func grokExporterEnv() bool {
	// grok 2.0.13 also turns the stream on for yes, on, and any case (live check 2026-12-07).
	return grokEnvTrue(os.Getenv("GROK_EXTERNAL_OTEL")) && os.Getenv("OTEL_LOGS_EXPORTER") == "otlp" && os.Getenv("OTEL_METRICS_EXPORTER") == "otlp"
}

func piOtel(ep Endpoint) map[string]any {
	return map[string]any{
		"endpoint":   ep.base(),
		"protocol":   "http/json",
		"spanNaming": "genai",
		"signals": map[string]any{
			"traces":  true,
			"metrics": true,
			"logs":    true,
		},
	}
}

func runPiInstall(req Request) (string, error) {
	if req.RunInstall != nil {
		return req.RunInstall(context.Background())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pi", "install", "npm:pi-otel")
	cmd.Dir = req.ProjectDir
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil {
		return text, fmt.Errorf("pi install npm:pi-otel: %w", err)
	}
	return text, nil
}

func (e Endpoint) base() string {
	return "http://" + net.JoinHostPort(e.Host, fmt.Sprint(e.HTTPPort))
}

// sessionsURL is the URL a session hook posts to. sdf hook emit accepts only
// the literal hosts 127.0.0.1 and [::1], so localhost and any 127.0.0.0/8
// address become 127.0.0.1, as hookLogsURL does for git hooks. Every writer
// of a session hook, and rollback, which rebuilds what init wrote, use it.
func sessionsURL(e Endpoint) string {
	e.Host = sessionsHost(e.Host)
	return e.base() + "/v1/sessions"
}

// sessionsHost maps localhost and 127.0.0.0/8 to 127.0.0.1. Any other host,
// including ::1, is returned as it is.
func sessionsHost(host string) string {
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil && v4[0] == 127 {
			return "127.0.0.1"
		}
	}
	return host
}

// literalLoopbackHost reports whether sdf hook emit accepts host.
func literalLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1"
}

// Check reports whether the HTTP health URL and the gRPC port answer.
// Reachable is true when either one does. gRPC is a TCP connect, not an RPC.
type Check struct {
	Text       string
	Reachable  bool
	HTTPStatus string
	GRPCStatus string
}

// Probe checks the receiver. It does not configure an agent.
func Probe(ep Endpoint) Check {
	if ep.Host == "" {
		ep.Host = "127.0.0.1"
	}
	if ep.HTTPPort == 0 {
		ep.HTTPPort = 4318
	}
	if ep.GRPCPort == 0 {
		ep.GRPCPort = 4317
	}
	// The host and ports go into a URL and a dial address; probe nothing
	// that sdf init would refuse to write.
	if err := checkEndpoint(&ep); err != nil {
		return Check{Text: "not probed: " + err.Error() + "\n", HTTPStatus: "not probed", GRPCStatus: "not probed"}
	}
	health := ep.base() + "/health"
	httpStatus := probeHTTP(health)
	grpcAddr := net.JoinHostPort(ep.Host, fmt.Sprint(ep.GRPCPort))
	grpcStatus := probeTCP(grpcAddr)
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", health, httpStatus)
	fmt.Fprintf(&b, "%s: %s\n", grpcAddr, grpcStatus)
	return Check{
		Text:       b.String(),
		Reachable:  strings.HasPrefix(httpStatus, "reachable") || strings.HasPrefix(grpcStatus, "reachable"),
		HTTPStatus: httpStatus,
		GRPCStatus: grpcStatus,
	}
}

func probeHTTP(health string) string {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(health)
	if err != nil {
		return "not reachable (" + trimErr(err) + ")"
	}
	defer resp.Body.Close()
	buf := make([]byte, 256)
	n, _ := resp.Body.Read(buf)
	body := strings.TrimSpace(string(buf[:n]))
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("not reachable (HTTP %d)", resp.StatusCode)
	}
	if body == "" {
		body = "HTTP 200"
	}
	return "reachable (" + body + ")"
}

func probeTCP(addr string) string {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return "not reachable (" + trimErr(err) + ")"
	}
	_ = conn.Close()
	return "reachable (TCP connect succeeded; this is not an OTLP response)"
}

func trimErr(err error) string {
	msg := err.Error()
	if len(msg) > 180 {
		msg = msg[:180]
	}
	return msg
}

// Configured reports whether the agent's local config or environment already
// points at this endpoint. It does not change files.
func Configured(req Request) (string, error) {
	if err := normalize(&req); err != nil {
		return "", err
	}
	if msg, ok := RemovedSupportError(req.Agent); ok {
		return "", errors.New(msg)
	}
	switch req.Agent {
	case "claude-code":
		return claudeConfigured(req), nil
	case "codex":
		return codexConfigured(req), nil
	case "qwen", "qwen-code":
		return qwenConfigured(req), nil
	case "pi":
		return piConfigured(req), nil
	case "grok":
		return grokConfigured(req), nil
	default:
		return "", fmt.Errorf("unknown agent %q (%s)", req.Agent, knownAgentsHint())
	}
}

func claudeConfigured(req Request) string {
	path := filepath.Join(req.Home, ".claude", "settings.json")
	want := req.Endpoint.base()
	envHit := strings.Contains(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), want) ||
		strings.Contains(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"), want) ||
		strings.Contains(os.Getenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"), want)
	fileHit := jsonEnvPointsAt(path, want)
	return fmt.Sprintf("claude-code process env points at %s: %t; %s points at %s: %t\n", want, envHit, path, want, fileHit)
}

func codexConfigured(req Request) string {
	path := filepath.Join(req.CodexHome, "config.toml")
	body, err := os.ReadFile(path)
	hit := err == nil && strings.Contains(string(body), req.Endpoint.base()) && hasOtelTable(string(body))
	return fmt.Sprintf("codex %s has [otel] pointing at %s: %t\n", path, req.Endpoint.base(), hit)
}

func piConfigured(req Request) string {
	project := filepath.Join(req.ProjectDir, ".pi", "settings.json")
	global := filepath.Join(req.Home, ".pi", "agent", "settings.json")
	want := req.Endpoint.base()
	envHit := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == want && os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL") == "http/json"
	return fmt.Sprintf("pi process env points at %s with http/json: %t; %s: %t; %s: %t\nProject settings are sdf init pi --write. Global settings are sdf init pi --write --global.\n",
		want, envHit, project, jsonPointsAt(project, want), global, jsonPointsAt(global, want))
}

func jsonEnvPointsAt(path, endpoint string) bool {
	root, err := readJSON(path)
	if err != nil {
		return false
	}
	env, _ := root["env"].(map[string]any)
	if env == nil {
		return false
	}
	for _, key := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"} {
		if text, _ := env[key].(string); strings.Contains(text, endpoint) {
			return true
		}
	}
	return false
}

func jsonPointsAt(path, endpoint string) bool {
	body, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(body), endpoint)
}

func readJSON(path string) (map[string]any, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, nil
}

func mergeStringMap(root map[string]any, key string, values map[string]string) (bool, error) {
	current, ok := root[key].(map[string]any)
	if root[key] != nil && !ok {
		return false, fmt.Errorf("%s is not an object; it was not changed", key)
	}
	if current == nil {
		current = map[string]any{}
	}
	changed := false
	for name, value := range values {
		have, _ := current[name].(string)
		if have != value {
			current[name] = value
			changed = true
		}
	}
	root[key] = current
	return changed, nil
}

func mergeAnyMap(root map[string]any, key string, values map[string]any) (bool, error) {
	current, ok := root[key].(map[string]any)
	if root[key] != nil && !ok {
		return false, fmt.Errorf("%s is not an object; it was not changed", key)
	}
	if current == nil {
		current = map[string]any{}
		root[key] = current
	}
	return mergeInto(current, values), nil
}

func mergeInto(dst, src map[string]any) bool {
	changed := false
	for key, value := range src {
		child, ok := value.(map[string]any)
		if !ok {
			if have, ok := dst[key]; !ok || !jsonEqual(have, value) {
				dst[key] = value
				changed = true
			}
			continue
		}
		existing, ok := dst[key].(map[string]any)
		if !ok {
			dst[key] = child
			changed = true
			continue
		}
		if mergeInto(existing, child) {
			changed = true
		}
	}
	return changed
}

func writeBytes(run *backup.Run, path string, body []byte, write bool) (string, error) {
	if !write {
		return "not written (pass --write)\n", nil
	}
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, body) {
		return path + " already has these values\n", nil
	} else if err != nil && !os.IsNotExist(err) {
		return "", readErr(path, err)
	}
	return replaceFile(run, path, body, 0o600)
}
