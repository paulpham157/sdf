package live

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall"
	"github.com/paulpham157/sdf/internal/store"
)

// Run measures the selected agents. An empty key returns a skipped report
// and does not listen or spawn a CLI. k must be from 1 to 100 once defaults
// are applied. Per-agent failures stay in the report; they do not abort the
// other agents.
func Run(ctx context.Context, opt Options) (Report, error) {
	opt = opt.withDefaults()
	if len(opt.Merge) > 0 {
		return mergeReportFiles(opt.Merge)
	}
	rep := Report{
		Schema:        schemaLive,
		Model:         opt.Model,
		K:             opt.K,
		OpenAIBase:    opt.OpenAIBase,
		AnthropicBase: opt.AnthropicBase,
	}
	if opt.Key == "" {
		rep.Skipped = true
		return rep, nil
	}
	if opt.K < 1 || opt.K > 100 {
		return Report{}, errors.New("k must be from 1 to 100")
	}
	if opt.Parallel < 1 || opt.Parallel > 32 {
		return Report{}, errors.New("parallel must be from 1 to 32")
	}
	if err := validateSetBase(opt.OpenAIBase); err != nil {
		return Report{}, err
	}
	if err := validateSetBase(opt.AnthropicBase); err != nil {
		return Report{}, err
	}
	agents, err := selectAgents(opt.Agents)
	if err != nil {
		return Report{}, err
	}
	needRun := false
	for _, a := range agents {
		if a.Support().OK {
			needRun = true
			break
		}
	}
	if needRun {
		if err := checkLiveEnv(opt, agents); err != nil {
			return Report{}, err
		}
	}
	fixtures, err := recall.Fixtures()
	if err != nil {
		return Report{}, err
	}
	sortFixtures(fixtures)
	if len(opt.FixtureNames) > 0 {
		fixtures, err = filterFixtures(fixtures, opt.FixtureNames)
		if err != nil {
			return Report{}, err
		}
	}

	var sdfBin, skill string
	if needRun {
		var owned bool
		sdfBin, owned, err = resolveSDF(ctx, opt)
		if err != nil {
			return Report{}, err
		}
		if owned {
			defer os.RemoveAll(filepath.Dir(sdfBin))
		}
		skill, err = findSkill(opt.SkillDir)
		if err != nil {
			return Report{}, err
		}
	}
	if needRun && opt.Install {
		prefix, err := os.MkdirTemp("", "sdf-recall-prefix-")
		if err != nil {
			return Report{}, err
		}
		defer os.RemoveAll(prefix)
		opt.cliPrefix = prefix
	}

	type ready struct {
		a   agent
		bin string
		ar  AgentReport
		run bool
	}
	prepared := make([]ready, len(agents))
	for i, a := range agents {
		bin, ar, run := readyAgent(ctx, opt, a)
		prepared[i] = ready{a: a, bin: bin, ar: ar, run: run}
	}

	type job struct {
		ai, fi, n int
	}
	var jobs []job
	acc := map[string]*scenarioAcc{}
	for i, p := range prepared {
		if !p.run {
			continue
		}
		for fi, fx := range fixtures {
			key := p.a.ID() + "\x00" + fx.Name
			acc[key] = &scenarioAcc{}
			for n := 0; n < opt.K; n++ {
				jobs = append(jobs, job{ai: i, fi: fi, n: n})
			}
		}
	}
	sem := make(chan struct{}, opt.Parallel)
	var wg sync.WaitGroup
	for ji, j := range jobs {
		if ctx.Err() != nil {
			for _, rest := range jobs[ji:] {
				key := prepared[rest.ai].a.ID() + "\x00" + fixtures[rest.fi].Name
				acc[key].fail(redact("canceled", opt.Key))
			}
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			defer func() { <-sem }()
			p := prepared[j.ai]
			fx := fixtures[j.fi]
			key := p.a.ID() + "\x00" + fx.Name
			if ctx.Err() != nil {
				acc[key].fail("canceled")
				return
			}
			result, runErr := runOnce(ctx, opt, p.a, p.bin, fx, sdfBin, skill, j.n)
			if runErr != nil {
				acc[key].fail(redact(runErr.Error(), opt.Key))
				return
			}
			acc[key].add(result.scored, result.capped, result.judged)
		}(j)
	}
	wg.Wait()

	var grand counts
	var grandJudge judgeAcc
	measured := 0
	for _, p := range prepared {
		ar := p.ar
		if p.run {
			var agentCounts counts
			var agentJudge judgeAcc
			for _, fx := range fixtures {
				key := p.a.ID() + "\x00" + fx.Name
				sc := acc[key].snapshot(fx.Name)
				ar.Scenarios = append(ar.Scenarios, sc)
				agentCounts.merge(countsFromScenario(sc))
				agentJudge.merge(acc[key].j)
			}
			pair := agentCounts.pair()
			ar.Overall = &pair
			ar.Judge = agentJudge.block()
			grandJudge.merge(agentJudge)
		}
		rep.Agents = append(rep.Agents, ar)
		if ar.Status == statusMeasured && ar.Overall != nil {
			measured++
			grand.merge(countsFrom(ar))
		}
	}
	if measured > 0 {
		pair := grand.pair()
		rep.Overall = &pair
	}
	if block := grandJudge.block(); block != nil {
		block.Provider = opt.JudgeProvider
		block.Model = opt.JudgeModel
		block.Prompt = judgePrompt
		rep.Judge = block
	}
	return rep, nil
}

// checkLiveEnv rejects a live run whose model or required base URL is
// empty, before any proxy or agent starts. Only the base URL of a protocol
// used by a selected, supported agent is required: Pi, Qwen Code, and Grok
// Build use the OpenAI base; Claude Code uses the Anthropic base. The
// error names each missing environment variable.
func checkLiveEnv(opt Options, agents []agent) error {
	var missing []string
	if strings.TrimSpace(opt.Model) == "" {
		missing = append(missing, "SDF_RECALL_MODEL")
	}
	needOpenAI, needAnthropic := false, false
	for _, a := range agents {
		sup := a.Support()
		if !sup.OK {
			continue
		}
		if sup.Protocol == protocolAnthropic {
			needAnthropic = true
		} else {
			needOpenAI = true
		}
	}
	if needOpenAI && strings.TrimSpace(opt.OpenAIBase) == "" {
		missing = append(missing, "SDF_RECALL_BASE_URL (or SDF_RECALL_OPENAI_BASE_URL)")
	}
	if needAnthropic && strings.TrimSpace(opt.AnthropicBase) == "" {
		missing = append(missing, "SDF_RECALL_ANTHROPIC_BASE_URL")
	}
	switch len(missing) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("%s is empty", missing[0])
	default:
		return fmt.Errorf("%s are empty", strings.Join(missing, ", "))
	}
}

type scenarioAcc struct {
	mu   sync.Mutex
	c    counts
	j    judgeAcc
	errs []string
}

func (s *scenarioAcc) fail(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.c.fail()
	if len(s.errs) < 8 && msg != "" {
		s.errs = append(s.errs, msg)
	}
}

func (s *scenarioAcc) add(sc recall.ScenarioResult, capped bool, judged *judgedRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.c.add(sc, capped)
	if judged != nil {
		s.j.add(judged)
	}
}

func (s *scenarioAcc) snapshot(name string) ScenarioReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	errs := append([]string(nil), s.errs...)
	sc := s.c.scenario(name, errs)
	sc.Judge = s.j.block()
	return sc
}

type onceResult struct {
	scored recall.ScenarioResult
	judged *judgedRun
	capped bool
}

func runOnce(ctx context.Context, opt Options, a agent, bin string, fx recall.Fixture, sdfBin, skill string, runIndex int) (onceResult, error) {
	if ctx.Err() != nil {
		return onceResult{}, ctx.Err()
	}
	root, err := os.MkdirTemp("", "sdf-recall-live-")
	if err != nil {
		return onceResult{}, err
	}
	defer os.RemoveAll(root)
	repo := filepath.Join(root, "repo")
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		return onceResult{}, err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return onceResult{}, err
	}
	if a.ID() == "pi" {
		if err := restorePiAgent(opt.cliPrefix, home); err != nil {
			return onceResult{}, err
		}
	}
	if err := gitInit(ctx, opt, repo); err != nil {
		return onceResult{}, err
	}
	db := filepath.Join(repo, "sdf-telemetry.sqlite")
	if err := ingest(db, fx); err != nil {
		return onceResult{}, err
	}
	prompt, err := transcript(fx)
	if err != nil {
		return onceResult{}, err
	}
	otlpPort, err := freePort()
	if err != nil {
		return onceResult{}, err
	}
	cmdServe := exec.Command(sdfBin, "serve",
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(otlpPort),
		"--db", db,
		"--no-ui",
	)
	cmdServe.Dir = repo
	cmdServe.Env = baseEnv(home, filepath.Dir(sdfBin), opt.Key)
	cmdServe.Stdout = io.Discard
	var serveErr bytes.Buffer
	cmdServe.Stderr = &limitWriter{buf: &serveErr, n: 2048}
	if err := cmdServe.Start(); err != nil {
		return onceResult{}, err
	}
	var stopOnce sync.Once
	stopServe := func() { stopOnce.Do(func() { stopProcess(cmdServe) }) }
	defer stopServe()
	if err := waitPort(ctx, otlpPort, 8*time.Second); err != nil {
		msg := truncate(redactSecrets(serveErr.String(), opt.Key), 300)
		if msg == "" {
			msg = err.Error()
		}
		return onceResult{}, fmt.Errorf("sdf serve: %s", msg)
	}
	px := newProxy(opt)
	openaiBase, anthropicBase, stopProxy, err := px.start()
	if err != nil {
		return onceResult{}, err
	}
	defer stopProxy()
	opt.proxyOpenAI = openaiBase
	opt.proxyAnthropic = anthropicBase
	sp := spec{
		Repo:          repo,
		Home:          home,
		OpenAIBase:    openaiBase,
		AnthropicBase: anthropicBase,
		Model:         opt.Model,
		OTLP:          "http://127.0.0.1:" + strconv.Itoa(otlpPort),
		SkillSrc:      skill,
		Prompt:        prompt,
		LocalToken:    px.gate,
	}
	inv, err := a.Prepare(ctx, sp)
	if err != nil {
		return onceResult{}, err
	}
	if len(inv.Argv) < 2 {
		return onceResult{}, fmt.Errorf("%s: empty command", a.ID())
	}
	runCtx, runCancel := context.WithTimeout(ctx, opt.RunTimeout)
	defer runCancel()
	cmd := exec.CommandContext(runCtx, bin, inv.Argv[1:]...)
	isolateAgentCommand(cmd)
	cmd.WaitDelay = 3 * time.Second
	cmd.Dir = repo
	// The repo database is not adopted from the working directory. Name it
	// so sdf decision add and link use the same file sdf serve is writing.
	cmd.Env = append(agentEnv(opt, home, filepath.Dir(sdfBin), a.Support().Protocol, inv, px.gate), "SDF_DB="+db)
	var stderrTail tailWriter
	stderrTail.max = 64 << 10
	logPath, logFile := openRunLog(opt, a.ID(), fx.Name, runIndex, px.gate)
	stderrSink := io.Writer(&stderrTail)
	if logFile != nil {
		defer logFile.Close()
		stderrSink = io.MultiWriter(&stderrTail, logFile)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = stderrSink
	runErr := cmd.Run()
	if logFile != nil {
		_ = logFile.Flush()
	}
	capped := px.cappedRun()
	stopServe()
	if runErr != nil {
		var detail string
		switch {
		case errors.Is(runCtx.Err(), context.DeadlineExceeded):
			detail = fmt.Sprintf("timeout after %s", opt.RunTimeout)
		case runCtx.Err() != nil:
			detail = "canceled"
		default:
			detail = noiseTail(redactSecrets(stderrTail.String(), opt.Key, px.gate), 4096)
			if detail == "" {
				detail = redactSecrets(runErr.Error(), opt.Key, px.gate)
			}
		}
		if logPath != "" {
			detail += " log: " + logPath
		}
		return onceResult{}, fmt.Errorf("%s: %s", a.ID(), detail)
	}
	scored, err := scoreDB(db, fx)
	if err != nil {
		return onceResult{}, err
	}
	judged := attachJudge(ctx, opt, a.ID(), db, fx, scored, runIndex)
	return onceResult{scored: scored, capped: capped, judged: judged}, nil
}

func ingest(db string, fx recall.Fixture) error {
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	recs, err := decodeFixture(fx)
	if err != nil {
		return err
	}
	if _, err := st.Insert(recs); err != nil {
		return err
	}
	return nil
}

func scoreDB(db string, fx recall.Fixture) (recall.ScenarioResult, error) {
	st, err := store.Open(db)
	if err != nil {
		return recall.ScenarioResult{}, err
	}
	defer st.Close()
	g, err := decision.Load(st)
	if err != nil {
		return recall.ScenarioResult{}, err
	}
	return recall.Score(fx, g), nil
}

func filterFixtures(all []recall.Fixture, names []string) ([]recall.Fixture, error) {
	by := map[string]recall.Fixture{}
	for _, fx := range all {
		by[fx.Name] = fx
	}
	seen := map[string]bool{}
	var out []recall.Fixture
	for _, name := range names {
		if seen[name] {
			return nil, fmt.Errorf("duplicate fixture %q", name)
		}
		seen[name] = true
		fx, ok := by[name]
		if !ok {
			return nil, fmt.Errorf("unknown fixture %q", name)
		}
		out = append(out, fx)
	}
	if len(out) == 0 {
		return nil, errors.New("no fixtures")
	}
	return out, nil
}

func sortFixtures(fx []recall.Fixture) {
	for i := 1; i < len(fx); i++ {
		j := i
		for j > 0 && fx[j].Name < fx[j-1].Name {
			fx[j], fx[j-1] = fx[j-1], fx[j]
			j--
		}
	}
}

func resolveSDF(ctx context.Context, opt Options) (string, bool, error) {
	if opt.SDFBin != "" {
		return opt.SDFBin, false, nil
	}
	root, err := moduleRoot()
	if err != nil {
		return "", false, err
	}
	dir, err := os.MkdirTemp("", "sdf-recall-bin-")
	if err != nil {
		return "", false, err
	}
	home, gitconfig, cleanup, err := isolatedHome()
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", false, err
	}
	defer cleanup()
	bin := filepath.Join(dir, "sdf")
	// -buildvcs=false: the binary is thrown away after the run, and git
	// under the temp HOME does not see a global safe.directory, so VCS
	// stamping would fail when the module is owned by another user.
	out, err := runCommand(ctx, opt, "go", []string{"build", "-buildvcs=false", "-o", bin, "./cmd/sdf"}, root, buildEnv(opt.Key, home, gitconfig))
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", false, fmt.Errorf("build sdf: %s", truncate(redact(string(out), opt.Key), 400))
	}
	return bin, true, nil
}

// readyAgent looks up a CLI, installing it into the run prefix when it is
// missing and --install is set. An install error is a warning when the
// binary is usable: the telemetry extension is optional. It is also
// included when the binary is still missing, so the failure is not discarded.
func readyAgent(ctx context.Context, opt Options, a agent) (bin string, ar AgentReport, run bool) {
	sup := a.Support()
	ar = AgentReport{ID: a.ID(), Name: a.Name(), Protocol: string(sup.Protocol)}
	if !sup.OK {
		ar.Status = statusUnsupported
		ar.Reason = sup.Reason
		return "", ar, false
	}
	bin, lookErr := opt.look(a.Binary())
	var installErr error
	if lookErr != nil && opt.Install && len(a.InstallCommands()) > 0 {
		installErr = installCLI(ctx, a, opt)
		bin, lookErr = opt.look(a.Binary())
	}
	failure := installFailure(installErr, opt.Key)
	if lookErr != nil {
		ar.Status = statusUnavailable
		ar.Reason = a.Binary() + " is not on PATH"
		if failure != "" {
			ar.Reason += ". Install failed: " + failure
		} else if hint := a.InstallHint(); hint != "" {
			ar.Reason += ". " + hint
		}
		return "", ar, false
	}
	if failure != "" {
		ar.Warning = "warning: " + failure
	}
	ar.Status = statusMeasured
	return bin, ar, true
}

func installFailure(err error, key string) string {
	if err == nil {
		return ""
	}
	return redact(err.Error(), key)
}

func installCLI(ctx context.Context, a agent, opt Options) error {
	prefix := opt.cliPrefix
	if prefix == "" {
		return errors.New("install prefix")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ignore := a.IgnoreInstallScripts()
	var errs []error
	for _, argv := range a.InstallCommands() {
		if len(argv) == 0 {
			continue
		}
		home := prefix
		if argv[0] == "pi" {
			home = piInstallHome(prefix)
			if err := os.MkdirAll(home, 0o700); err != nil {
				errs = append(errs, err)
				return errors.Join(errs...)
			}
		}
		argv = rewriteInstall(argv, prefix, ignore)
		// exec looks up a bare name on the parent PATH and ignores cmd.Env,
		// so `pi` would miss the binary npm just placed in prefix/bin.
		bin, err := opt.look(argv[0])
		if err != nil {
			errs = append(errs, commandFailure(argv[0], nil, err, opt.Key))
			continue
		}
		out, err := runCommand(ctx, opt, bin, argv[1:], "", installEnv(ignore, home, prefix))
		if err != nil {
			errs = append(errs, commandFailure(argv[0], out, err, opt.Key))
		}
	}
	return errors.Join(errs...)
}

func commandFailure(name string, out []byte, err error, key string) error {
	msg := strings.TrimSpace(redact(string(out), key))
	status := ""
	if err != nil {
		status = redact(err.Error(), key)
	}
	const limit = 200
	switch {
	case msg == "" && status == "":
		msg = "failed"
	case msg == "":
		msg = status
	case status != "" && !strings.Contains(msg, status):
		suffix := " (" + status + ")"
		room := limit - len(suffix)
		if room < 1 {
			msg = truncate(status, limit)
		} else {
			msg = truncate(msg, room) + suffix
		}
	default:
		msg = truncate(msg, limit)
	}
	return fmt.Errorf("%s: %s", name, msg)
}

func runCommand(ctx context.Context, opt Options, name string, args []string, dir string, env []string) ([]byte, error) {
	// A nil env would make os/exec inherit os.Environ, including the real
	// HOME and credentials. An empty slice is an explicit empty environment.
	if env == nil {
		env = []string{}
	}
	if opt.execCmd != nil {
		return opt.execCmd(ctx, name, args, dir, env)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = env
	return cmd.CombinedOutput()
}

// piInstallHome is where `pi install` writes ~/.pi. Each Pi run copies
// that tree into its own home, which is where Pi loads extensions.
func piInstallHome(prefix string) string {
	return filepath.Join(prefix, "pi-home")
}

// installEnv is an allowlist. The parent environment is not copied, so
// npm tokens and cloud keys are not visible to the installer. Every
// supported adapter sets NPM_CONFIG_IGNORE_SCRIPTS.
func installEnv(ignoreScripts bool, home, prefix string) []string {
	env := allowEnv(home, joinPath(filepath.Join(prefix, "bin")))
	env = append(env,
		"NPM_CONFIG_PREFIX="+prefix,
		"NPM_CONFIG_CACHE="+filepath.Join(prefix, "npm-cache"),
	)
	// The installer keeps the proxy and CA variables and nothing else from
	// the parent.
	for _, name := range []string{
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "no_proxy", "all_proxy",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
	} {
		if v := os.Getenv(name); v != "" && !strings.ContainsAny(v, "\r\n") {
			if httpProxyName(name) {
				v = stripURLUserinfo(v, "http")
				if v == "" {
					continue
				}
			}
			env = append(env, name+"="+v)
		}
	}
	if ignoreScripts {
		env = append(env, "NPM_CONFIG_IGNORE_SCRIPTS=true")
	}
	return env
}

func restorePiAgent(prefix, home string) error {
	if prefix == "" || home == "" {
		return nil
	}
	src := filepath.Join(piInstallHome(prefix), ".pi")
	if _, err := os.Stat(src); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return copyTree(src, filepath.Join(home, ".pi"))
}

// rewriteInstall points an npm install at prefix. ignoreScripts adds
// --ignore-scripts; otherwise that flag is removed so a required
// postinstall can run. Commands that are not npm are unchanged. The
// prefix is a directory this run created, not the user's npm prefix.
func rewriteInstall(argv []string, prefix string, ignoreScripts bool) []string {
	if len(argv) == 0 || argv[0] != "npm" || prefix == "" {
		return argv
	}
	out := make([]string, 0, len(argv)+4)
	out = append(out, argv[0])
	hasPrefix := false
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if a == "--ignore-scripts" {
			continue
		}
		if a == "--prefix" && i+1 < len(argv) {
			hasPrefix = true
		}
		out = append(out, a)
	}
	if !hasPrefix {
		out = append(out, "--prefix", prefix)
	}
	if ignoreScripts {
		out = append(out, "--ignore-scripts")
	}
	return out
}

func gitInit(ctx context.Context, opt Options, repo string) error {
	home, gitconfig, cleanup, err := isolatedHome()
	if err != nil {
		return err
	}
	defer cleanup()
	env := gitCommandEnv(home, gitconfig)
	steps := [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "recall@example.invalid"},
		{"config", "user.name", "sdf-recall"},
		{"commit", "--allow-empty", "-m", "init"},
	}
	for _, args := range steps {
		out, err := runCommand(ctx, opt, "git", args, repo, env)
		if err != nil {
			return fmt.Errorf("git %s: %s", args[0], truncate(redact(string(out), opt.Key), 200))
		}
	}
	return nil
}

// isolatedHome is a HOME for git and go. Those tools read ~/.gitconfig,
// credential helpers, and hooks from the real home, so each invocation
// gets a directory this run created and an empty global gitconfig. The
// caller removes it when the command finishes.
func isolatedHome() (home, gitconfig string, cleanup func(), err error) {
	home, err = os.MkdirTemp("", "sdf-recall-tool-home-")
	if err != nil {
		return "", "", nil, err
	}
	gitconfig = filepath.Join(home, "gitconfig")
	if err = os.WriteFile(gitconfig, nil, 0o600); err != nil {
		_ = os.RemoveAll(home)
		return "", "", nil, err
	}
	return home, gitconfig, func() { _ = os.RemoveAll(home) }, nil
}

func gitCommandEnv(home, gitconfig string) []string {
	env := allowEnv(home, os.Getenv("PATH"))
	env = append(env,
		"GIT_AUTHOR_NAME=sdf-recall",
		"GIT_AUTHOR_EMAIL=recall@example.invalid",
		"GIT_COMMITTER_NAME=sdf-recall",
		"GIT_COMMITTER_EMAIL=recall@example.invalid",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+gitconfig,
	)
	return env
}

// stopProcess asks sdf serve to shut down on SIGTERM and waits for it to
// exit, so SQLite closes before the store is scored. Kill follows if it is
// still running after 2 seconds. Call it once.
func stopProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	n := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		return 0, err
	}
	return n, nil
}

func waitPort(ctx context.Context, port int, d time.Duration) error {
	deadline := time.Now().Add(d)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	var last error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		last = err
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if last == nil {
		last = errors.New("timed out")
	}
	return last
}

func (o Options) look(name string) (string, error) {
	if o.cliPrefix != "" {
		p := filepath.Join(o.cliPrefix, "bin", name)
		if executableFile(p) {
			return p, nil
		}
	}
	if o.LookPath != nil {
		return o.LookPath(name)
	}
	return exec.LookPath(name)
}

func executableFile(path string) bool {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode()&0o111 != 0
}

func baseEnv(home, sdfDir, key string) []string {
	return filterKey(allowEnv(home, prependPath(sdfDir)), key)
}

// allowEnv is the process environment for installers, git, and CLIs.
// It does not copy os.Environ, so npm tokens and cloud credentials stay
// out of those processes. TERM is copied when the parent set it.
func allowEnv(home, path string) []string {
	if home == "" {
		home = os.TempDir()
	}
	env := []string{
		"PATH=" + path,
		"HOME=" + home,
		"TMPDIR=" + os.TempDir(),
		"LANG=C.UTF-8",
	}
	if term := os.Getenv("TERM"); term != "" && !strings.ContainsAny(term, "\r\n") {
		env = append(env, "TERM="+term)
	}
	return env
}

// buildEnv is the allowlist for `go build`. Go toolchain variables and
// the usual proxy and certificate variables are kept. Everything else
// from the parent, including npm and cloud credentials, is dropped.
// home is a directory this run created, so git started by the toolchain
// does not read the operator's gitconfig. gitconfig is an empty file in
// that home. GOCACHE, GOMODCACHE, and GOPATH stay on the persistent cache
// when the parent set them, and otherwise point at the usual locations
// under the real home, so a build is not cold on every run. GOENV is
// pinned to the parent's resolved path so `go env -w` settings such as
// GOPRIVATE still apply. Process environment overrides that file, so
// GOAUTH=off and a GOPROXY with userinfo removed are set explicitly:
// the file can contain GOAUTH or a GOPROXY with credentials.
func buildEnv(key, home, gitconfig string) []string {
	env := appendAllowedParentEnv(allowEnv(home, os.Getenv("PATH")), key)
	env = append(env, "CGO_ENABLED=0")
	env = pinGoCaches(env, key)
	env = pinGoEnv(env, key)
	// Explicit values win over the pinned GOENV file.
	env = append(env, "GOAUTH=off", "GOPROXY="+effectiveGoProxy(key))
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+gitconfig)
	return env
}

// pinGoEnv points GOENV at the parent's resolved file when the child does
// not already have one. The temp HOME would otherwise make go look for
// go env -w settings under that home.
func pinGoEnv(env []string, key string) []string {
	return ensureNonEmpty(env, "GOENV", parentGoEnv(key))
}

func parentGoEnv(key string) string {
	if v := envUnlessKey("GOENV", key); v != "" {
		return v
	}
	if v, err := goEnvValue("GOENV", key); err == nil && v != "" && (key == "" || !strings.Contains(v, key)) {
		return v
	}
	return defaultGoEnvFile()
}

func defaultGoEnvFile() string {
	if runtime.GOOS == "windows" {
		if dir, err := os.UserConfigDir(); err == nil && dir != "" {
			return filepath.Join(dir, "Go", "env")
		}
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "go", "env")
	}
	return filepath.Join(realHomeDir(), ".config", "go", "env")
}

// defaultGoProxy is the GOPROXY the go command uses when GOPROXY is unset.
const defaultGoProxy = "https://proxy.golang.org,direct"

// goEnvTimeout bounds `go env`. A hang must not stall the live runner.
var goEnvTimeout = 5 * time.Second

// effectiveGoProxy is the GOPROXY the build should use: the parent
// environment when it set one, otherwise `go env GOPROXY` (which reads
// the GOENV file). Userinfo is stripped. An entry that cannot be parsed
// without leaving an '@' is dropped. If nothing remains, the value is
// off so the GOENV file cannot put a credentialed list back. When `go env`
// fails or times out, the value is the Go default so public modules
// still fetch.
func effectiveGoProxy(key string) string {
	if v := os.Getenv("GOPROXY"); v != "" && (key == "" || !strings.Contains(v, key)) {
		return cleanedGoProxy(v, key)
	}
	v, err := goEnvValue("GOPROXY", key)
	if err != nil {
		return defaultGoProxy
	}
	if v == "" || (key != "" && strings.Contains(v, key)) {
		return "off"
	}
	return cleanedGoProxy(v, key)
}

func cleanedGoProxy(raw, key string) string {
	cleaned := sanitizeGOPROXY(raw)
	if cleaned == "" || (key != "" && strings.Contains(cleaned, key)) {
		return "off"
	}
	return cleaned
}

func goEnvValue(name, key string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), goEnvTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", name)
	// The allowlist, not os.Environ. Lookup of the go binary still uses
	// the parent PATH; the process itself does not see the parent env.
	cmd.Env = goEnvQueryEnv(key)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// goEnvQueryEnv is the environment for `go env`. HOME is the real home,
// so the command resolves GOENV outside the temp home used for the build.
func goEnvQueryEnv(key string) []string {
	home := envUnlessKey("HOME", key)
	if home == "" {
		home = realHomeDir()
	}
	return appendAllowedParentEnv(allowEnv(home, os.Getenv("PATH")), key)
}

// appendAllowedParentEnv copies the parent's allowlisted variables.
// HTTP_PROXY, HTTPS_PROXY, and ALL_PROXY, in either letter case, have
// userinfo removed.
func appendAllowedParentEnv(env []string, key string) []string {
	for _, e := range os.Environ() {
		name, val, ok := strings.Cut(e, "=")
		if !ok || !allowedBuildVar(name) {
			continue
		}
		if key != "" && strings.Contains(val, key) {
			continue
		}
		if httpProxyName(name) {
			val = stripURLUserinfo(val, "http")
			if val == "" || (key != "" && strings.Contains(val, key)) {
				continue
			}
			e = name + "=" + val
		}
		env = append(env, e)
	}
	return env
}

// sanitizeGOPROXY strips userinfo from a comma-separated list whose
// elements may be pipe-separated alternatives. "off" and "direct" are
// kept. The URL is kept without its userinfo; dropping the whole entry
// is only for a value that still cannot be parsed.
func sanitizeGOPROXY(raw string) string {
	var groups []string
	for _, group := range strings.Split(raw, ",") {
		var alts []string
		for _, alt := range strings.Split(group, "|") {
			cleaned := stripURLUserinfo(strings.TrimSpace(alt), "https")
			if cleaned == "" {
				continue
			}
			alts = append(alts, cleaned)
		}
		if len(alts) > 0 {
			groups = append(groups, strings.Join(alts, "|"))
		}
	}
	return strings.Join(groups, ",")
}

// stripURLUserinfo removes userinfo from one proxy or GOPROXY entry.
// defaultScheme is "http" for HTTP_PROXY, HTTPS_PROXY, and ALL_PROXY, and
// "https" for GOPROXY. An entry with no "://" is parsed with that scheme
// so user:pass@host:port keeps the host. Proxy variables are written back
// without a scheme: Go's proxy parser accepts host:port and prepends
// http:// itself. A schemeless GOPROXY entry is written with https://,
// because the go command rejects a proxy URL that has no scheme.
func stripURLUserinfo(raw, defaultScheme string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.Contains(raw, "@") {
		return raw
	}
	schemeless := !strings.Contains(raw, "://")
	parse := raw
	if schemeless {
		parse = defaultScheme + "://" + raw
	}
	u, err := url.Parse(parse)
	if err != nil || u.User == nil || u.Host == "" {
		return ""
	}
	u.User = nil
	if schemeless && defaultScheme == "http" {
		u.Scheme = ""
		return strings.TrimPrefix(u.String(), "//")
	}
	return u.String()
}

func httpProxyName(name string) bool {
	switch strings.ToUpper(name) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
		return true
	}
	return false
}

// pinGoCaches fills GOCACHE, GOMODCACHE, and GOPATH when the child
// environment does not already have a non-empty value. Defaults come
// from the parent process, whose HOME is still the real one.
func pinGoCaches(env []string, key string) []string {
	gopath, gocache, gomodcache := goCacheDefaults(key)
	env = ensureNonEmpty(env, "GOPATH", gopath)
	env = ensureNonEmpty(env, "GOCACHE", gocache)
	env = ensureNonEmpty(env, "GOMODCACHE", gomodcache)
	return env
}

func goCacheDefaults(key string) (gopath, gocache, gomodcache string) {
	gopath = envUnlessKey("GOPATH", key)
	if gopath == "" {
		gopath = filepath.Join(realHomeDir(), "go")
	}
	gocache = envUnlessKey("GOCACHE", key)
	if gocache == "" {
		// Prefer XDG_CACHE_HOME. On Darwin, os.UserCacheDir ignores it
		// and returns $HOME/Library/Caches, which would pin the build
		// cache under a test HOME or an isolated HOME if that leaked.
		if xdg := envUnlessKey("XDG_CACHE_HOME", key); xdg != "" {
			gocache = filepath.Join(xdg, "go-build")
		} else if dir, err := os.UserCacheDir(); err == nil && dir != "" {
			gocache = filepath.Join(dir, "go-build")
		} else {
			gocache = filepath.Join(realHomeDir(), ".cache", "go-build")
		}
	}
	gomodcache = envUnlessKey("GOMODCACHE", key)
	if gomodcache == "" {
		first := gopath
		if i := strings.Index(gopath, string(os.PathListSeparator)); i >= 0 {
			first = gopath[:i]
		}
		gomodcache = filepath.Join(first, "pkg", "mod")
	}
	return gopath, gocache, gomodcache
}

func envUnlessKey(name, key string) string {
	v := os.Getenv(name)
	if v == "" || (key != "" && strings.Contains(v, key)) {
		return ""
	}
	return v
}

func realHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return os.TempDir()
	}
	return home
}

func ensureNonEmpty(env []string, name, value string) []string {
	if value == "" {
		return env
	}
	prefix := name + "="
	for i, e := range env {
		if !strings.HasPrefix(e, prefix) {
			continue
		}
		if strings.TrimPrefix(e, prefix) == "" {
			env[i] = prefix + value
		}
		return env
	}
	return append(env, prefix+value)
}

func allowedBuildVar(name string) bool {
	switch name {
	// GOAUTH and GOPROXY are not copied. buildEnv sets GOAUTH=off and a
	// GOPROXY with userinfo removed, so neither the environment nor the
	// GOENV file can pass credentials to the build.
	case "PATH", "HOME", "TMPDIR", "TEMP", "TMP", "LANG", "TERM", "LC_ALL", "LC_CTYPE", "CGO_ENABLED",
		"GOAUTH", "GOPROXY":
		return false
	}
	if strings.HasPrefix(name, "GO") {
		return true
	}
	switch name {
	case "CC", "CXX", "AR",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "no_proxy", "all_proxy":
		return true
	}
	return false
}

func agentEnv(opt Options, home, sdfDir string, proto protocol, inv invocation, token string) []string {
	var binDir string
	if opt.cliPrefix != "" {
		binDir = filepath.Join(opt.cliPrefix, "bin")
	}
	env := allowEnv(home, joinPath(binDir, sdfDir))
	env = append(env,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"XDG_DATA_HOME="+filepath.Join(home, ".local", "share"),
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"SDF_RECALL_PROTOCOL="+string(proto),
	)
	switch proto {
	case protocolAnthropic:
		env = append(env, "SDF_RECALL_MODEL_BASE="+opt.proxyAnthropic)
	default:
		env = append(env, "SDF_RECALL_MODEL_BASE="+opt.proxyOpenAI)
	}
	blocked := map[string]bool{
		"SDF_RECALL_API_KEY":  true,
		"TOKENROUTER_API_KEY": true,
		localTokenEnv:         true,
	}
	for _, name := range inv.SecretEnv {
		if name != "" {
			blocked[name] = true
		}
	}
	for k, v := range inv.Env {
		if blocked[k] || containsProviderKey(v, opt.Key) {
			continue
		}
		env = append(env, k+"="+v)
	}
	for k, v := range opt.ExtraEnv {
		if k == "" || blocked[k] || containsProviderKey(v, opt.Key) {
			continue
		}
		env = append(env, k+"="+v)
	}
	if token != "" {
		env = append(env, localTokenEnv+"="+token)
		for name := range blocked {
			if name == "SDF_RECALL_API_KEY" || name == "TOKENROUTER_API_KEY" || name == localTokenEnv {
				continue
			}
			env = append(env, name+"="+token)
		}
	}
	return env
}

func containsProviderKey(v, key string) bool {
	if key == "" || v == "" {
		return false
	}
	if strings.Contains(v, key) {
		return true
	}
	if enc := url.QueryEscape(key); enc != key && strings.Contains(v, enc) {
		return true
	}
	return strings.Contains(v, base64.StdEncoding.EncodeToString([]byte(key)))
}

func prependPath(dir string) string {
	return joinPath(dir)
}

func joinPath(dirs ...string) string {
	var parts []string
	for _, d := range dirs {
		if d != "" {
			parts = append(parts, d)
		}
	}
	if p := os.Getenv("PATH"); p != "" {
		parts = append(parts, p)
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

func filterKey(env []string, key string) []string {
	drop := map[string]bool{
		"SDF_RECALL_API_KEY":       true,
		"TOKENROUTER_API_KEY":      true,
		"ANTHROPIC_AUTH_TOKEN":     true,
		"OPENAI_API_KEY":           true,
		"COPILOT_PROVIDER_API_KEY": true,
	}
	var out []string
	for _, e := range env {
		name, val, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		if drop[name] {
			continue
		}
		if key != "" && strings.Contains(val, key) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func mergeReportFiles(paths []string) (Report, error) {
	seen := map[string]bool{}
	var parts []Report
	for _, path := range paths {
		key := path
		if abs, err := filepath.Abs(path); err == nil {
			key = filepath.Clean(abs)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		b, err := os.ReadFile(path)
		if err != nil {
			return Report{}, err
		}
		var rep Report
		if err := json.Unmarshal(b, &rep); err != nil {
			return Report{}, fmt.Errorf("%s: %w", path, err)
		}
		parts = append(parts, rep)
	}
	return mergeReports(parts)
}

func openRunLog(opt Options, agent, scenario string, runIndex int, token string) (string, *runLog) {
	if opt.OutDir == "" {
		return "", nil
	}
	path := filepath.Join(opt.OutDir, agent, scenario, fmt.Sprintf("run-%d.log", runIndex+1))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", nil
	}
	fmt.Fprintf(f, "agent=%s scenario=%s run=%d\n", agent, scenario, runIndex+1)
	l := &runLog{f: f}
	l.rw.w = f
	l.rw.secrets = secretList(opt.Key, token)
	return path, l
}

type runLog struct {
	f  *os.File
	rw redactWriter
}

func (l *runLog) Write(p []byte) (int, error) { return l.rw.Write(p) }

func (l *runLog) Flush() error { return l.rw.Flush() }

func (l *runLog) Close() error {
	err := l.rw.Flush()
	err2 := l.f.Close()
	if err != nil {
		return err
	}
	return err2
}

type redactWriter struct {
	w       io.Writer
	secrets []string
	hold    []byte
}

func (r *redactWriter) Write(p []byte) (int, error) {
	r.hold = append(r.hold, p...)
	keep := 512
	for _, s := range r.secrets {
		if n := len(s) * 2; n > keep {
			keep = n
		}
	}
	for {
		i := bytes.IndexByte(r.hold, '\n')
		if i < 0 {
			break
		}
		line := redactSecrets(string(r.hold[:i+1]), r.secrets...)
		r.hold = append([]byte{}, r.hold[i+1:]...)
		if _, err := io.WriteString(r.w, line); err != nil {
			return len(p), err
		}
	}
	if len(r.hold) > 64<<10 {
		cut := len(r.hold) - keep
		if cut < 1 {
			return len(p), nil
		}
		if _, err := io.WriteString(r.w, redactSecrets(string(r.hold[:cut]), r.secrets...)); err != nil {
			return len(p), err
		}
		r.hold = append([]byte{}, r.hold[cut:]...)
	}
	return len(p), nil
}

func (r *redactWriter) Flush() error {
	if len(r.hold) == 0 {
		return nil
	}
	s := redactSecrets(string(r.hold), r.secrets...)
	r.hold = nil
	_, err := io.WriteString(r.w, s)
	return err
}

type tailWriter struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.max <= 0 {
		w.max = 64 << 10
	}
	w.buf = append(w.buf, p...)
	if len(w.buf) > w.max {
		w.buf = append([]byte{}, w.buf[len(w.buf)-w.max:]...)
	}
	return len(p), nil
}

func (w *tailWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf)
}

func noiseTail(s string, n int) string {
	filtered := filterNoise(s)
	if strings.TrimSpace(filtered) == "" {
		filtered = s
	}
	return strings.TrimSpace(tailText(filtered, n))
}

func filterNoise(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || isNoise(t) {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func isNoise(t string) bool {
	if strings.HasPrefix(t, "(node:") && strings.Contains(t, "Warning:") {
		return true
	}
	if strings.HasPrefix(t, "(Use `node --trace-") {
		return true
	}
	if strings.Contains(t, "ExperimentalWarning") || strings.Contains(t, "DeprecationWarning") {
		return true
	}
	return strings.HasPrefix(t, "npm warn") || strings.HasPrefix(t, "npm WARN")
}

func tailText(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

var (
	bearerRE = regexp.MustCompile(`(?i)Bearer\s+\S+`)
	skRE     = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`)
)

// Redact replaces the provider key and common token shapes with a
// placeholder. An empty key still redacts Bearer and sk- tokens.
func Redact(text, key string) string { return redact(text, key) }

// ExitCode is 130 when the run was interrupted, 1 for any other error,
// and 0 for a finished or skipped report.
func ExitCode(ctx context.Context, err error) int {
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return 130
	}
	if err != nil {
		return 1
	}
	return 0
}

func secretList(parts ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func redactSecrets(s string, secrets ...string) string {
	if len(secrets) == 0 {
		return redact(s, "")
	}
	for _, sec := range secrets {
		s = redact(s, sec)
	}
	return s
}

func redact(s, key string) string {
	if s == "" {
		return s
	}
	if key != "" {
		s = strings.ReplaceAll(s, key, "[redacted]")
		if enc := url.QueryEscape(key); enc != "" && enc != key {
			s = strings.ReplaceAll(s, enc, "[redacted]")
		}
		if enc := url.PathEscape(key); enc != "" && enc != key {
			s = strings.ReplaceAll(s, enc, "[redacted]")
		}
		for _, enc := range []string{
			base64.StdEncoding.EncodeToString([]byte(key)),
			base64.RawStdEncoding.EncodeToString([]byte(key)),
			base64.URLEncoding.EncodeToString([]byte(key)),
		} {
			if enc != "" && enc != key {
				s = strings.ReplaceAll(s, enc, "[redacted]")
			}
		}
	}
	s = bearerRE.ReplaceAllString(s, "Bearer [redacted]")
	s = skRE.ReplaceAllString(s, "[redacted]")
	return s
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

type limitWriter struct {
	buf *bytes.Buffer
	n   int
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.buf.Len() < w.n {
		remain := w.n - w.buf.Len()
		if len(p) > remain {
			_, _ = w.buf.Write(p[:remain])
		} else {
			_, _ = w.buf.Write(p)
		}
	}
	return len(p), nil
}

func countsFrom(ar AgentReport) counts {
	if ar.Overall == nil {
		return counts{}
	}
	o := ar.Overall
	return counts{
		runs:   o.Runs,
		scored: o.Scored,
		failed: o.Failed,
		capped: o.Capped,
		decL:   o.Decisions.Labeled,
		decR:   o.Decisions.Recorded,
		decH:   o.Decisions.Hits,
		linkL:  o.Links.Labeled,
		linkR:  o.Links.Recorded,
		linkH:  o.Links.Hits,
	}
}
