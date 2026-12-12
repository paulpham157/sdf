// Package action tests the scripts of .github/actions/sdf-verify the way a
// runner calls them: GITHUB_ACTION_PATH, RUNNER_TEMP, GITHUB_OUTPUT, and
// GITHUB_STEP_SUMMARY set, inputs as SDF_* variables, and a subject
// repository cloned from a "remote" so origin/<base> exists.
package action

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func actionDir(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", ".github", "actions", "sdf-verify")
}

func need(t *testing.T, tools ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the action scripts are bash")
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
}

// The composite action ends ERROR before checkout or runner setup. A label
// value is not passed to a shell.
func TestDeprecatedActionExitsBeforeRunnerSetup(t *testing.T) {
	need(t, "bash")
	action := actionDir(t)
	body, err := os.ReadFile(filepath.Join(action, "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, banned := range []string{"runner-setup.sh", "build.sh", "actions/checkout", "actions/setup-go"} {
		if strings.Contains(text, banned) {
			t.Fatalf("action.yml still contains %q", banned)
		}
	}

	dir := t.TempDir()
	outFile, summary := filepath.Join(dir, "output"), filepath.Join(dir, "summary")
	canary := filepath.Join(dir, "pwned")
	cmd := exec.Command("bash", filepath.Join(action, "verify.sh"))
	cmd.Env = append(os.Environ(),
		"GITHUB_OUTPUT="+outFile,
		"GITHUB_STEP_SUMMARY="+summary,
		"SDF_LABELS=[\"sdf-task:$(touch "+canary+")\"]",
		"SDF_REPO="+filepath.Join(dir, "missing"),
	)
	log, err := cmd.CombinedOutput()
	code := 0
	if x, ok := err.(*exec.ExitError); ok {
		code = x.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if code != 3 {
		t.Fatalf("exit %d\n%s", code, log)
	}
	out, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "status=ERROR") || !strings.Contains(string(sum), "no longer runs the task exam") {
		t.Fatalf("out %q summary %q log %q", out, sum, log)
	}
	if _, err := os.Stat(canary); err == nil {
		t.Fatal("a label name ran as shell")
	}
}

// runner-setup.sh changes nothing off GitHub-hosted runners unless asked,
// and says what it changed.
func TestRunnerSetup(t *testing.T) {
	need(t, "bash")
	action := actionDir(t)
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	// Fake sudo and systemctl: record calls; docker.socket is "active".
	for name, body := range map[string]string{
		"sudo":      "echo \"sudo $*\" >>" + calls + "\nexit 0\n",
		"systemctl": "echo \"systemctl $*\" >>" + calls + "\ncase \"$*\" in *docker.socket*) exit 0;; esac\nexit 3\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(vars ...string) (string, string, int) {
		os.Remove(calls)
		cmd := exec.Command("bash", filepath.Join(action, "runner-setup.sh"))
		cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin"}, vars...)
		out, err := cmd.CombinedOutput()
		code := 0
		if x, ok := err.(*exec.ExitError); ok {
			code = x.ExitCode()
		}
		b, _ := os.ReadFile(calls)
		return string(out), string(b), code
	}
	for _, vars := range [][]string{{}, {"RUNNER_ENVIRONMENT=self-hosted"}, {"RUNNER_ENVIRONMENT=github-hosted", "SDF_CONFIGURE_RUNNER=false"}} {
		out, c, code := run(vars...)
		if code != 0 || strings.Contains(c, "sudo") || !strings.Contains(out, "::notice") {
			t.Fatalf("%v: exit %d calls %q out %q", vars, code, c, out)
		}
	}
	if _, _, code := run("SDF_CONFIGURE_RUNNER=yes"); code != 1 {
		t.Fatalf("bad input exit %d", code)
	}
	out, c, code := run("RUNNER_ENVIRONMENT=github-hosted")
	if code != 0 || !strings.Contains(c, "sudo -n systemctl stop docker.socket") || !strings.Contains(out, "stopped or locked: docker.socket") {
		t.Fatalf("exit %d calls %q out %q", code, c, out)
	}
	if b, _ := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); strings.TrimSpace(string(b)) == "1" &&
		(!strings.Contains(c, "sudo -n sysctl -q -w kernel.apparmor_restrict_unprivileged_userns=0") || !strings.Contains(out, "set kernel.apparmor_restrict_unprivileged_userns=0")) {
		t.Fatalf("sysctl: calls %q out %q", c, out)
	}
	if _, c, _ := run("SDF_CONFIGURE_RUNNER=true"); !strings.Contains(c, "systemctl stop docker.socket") {
		t.Fatalf("true on any runner: %q", c)
	}
}

// Verdict bytes the deprecated path wrote before the ledger input existed.
const (
	deprecatedStdout  = "::error title=sdf verify::sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)\n"
	deprecatedOutput  = "status=ERROR\n"
	deprecatedSummary = "## sdf verify: ERROR\n\n`sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)`\n"
)

func scriptEnv(outFile, summary string, extra ...string) []string {
	drop := map[string]bool{
		"SDF_ACTION_LEDGER":   true,
		"SDF_BIN":             true,
		"SDF_LEDGER":          true,
		"GITHUB_OUTPUT":       true,
		"GITHUB_STEP_SUMMARY": true,
		"RUNNER_TEMP":         true,
		"GITHUB_ACTION_PATH":  true,
	}
	env := make([]string, 0, len(os.Environ())+len(extra)+2)
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if drop[k] {
			continue
		}
		env = append(env, e)
	}
	env = append(env, "GITHUB_OUTPUT="+outFile, "GITHUB_STEP_SUMMARY="+summary)
	return append(env, extra...)
}

func runVerify(t *testing.T, extra ...string) (stdout, output, summary string, code int) {
	t.Helper()
	dir := t.TempDir()
	outFile, sumFile := filepath.Join(dir, "output"), filepath.Join(dir, "summary")
	cmd := exec.Command("bash", filepath.Join(actionDir(t), "verify.sh"))
	cmd.Env = scriptEnv(outFile, sumFile, extra...)
	log, err := cmd.CombinedOutput()
	code = 0
	if x, ok := err.(*exec.ExitError); ok {
		code = x.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(sumFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(log), string(out), string(sum), code
}

// ledger false, and omitting the input, keep the deprecated verdict bytes.
func TestLedgerFalseKeepsDeprecatedVerdict(t *testing.T) {
	need(t, "bash")
	for _, extra := range [][]string{nil, {"SDF_ACTION_LEDGER=false"}, {"SDF_ACTION_LEDGER="}, {"SDF_ACTION_LEDGER=true "}} {
		stdout, output, summary, code := runVerify(t, extra...)
		if code != 3 || stdout != deprecatedStdout || output != deprecatedOutput || summary != deprecatedSummary {
			t.Fatalf("extra %v:\nexit %d\nstdout %q\noutput %q\nsummary %q", extra, code, stdout, output, summary)
		}
	}
}

var headLine = regexp.MustCompile(`seq [0-9]+ entry_hash sha256:[0-9a-f]{64}`)

func outputValue(text, key string) string {
	prefix := key + "="
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	return ""
}

// ledger true prints sdf audit head to the log and the job summary, and
// sdf audit verify --expect-prefix accepts that pin. A tampered file does not.
func TestLedgerTruePinsHead(t *testing.T) {
	need(t, "bash", "go")
	action := actionDir(t)
	runner := t.TempDir()
	stdout, output, summary, code := runVerify(t,
		"SDF_ACTION_LEDGER=true",
		"GITHUB_ACTION_PATH="+action,
		"RUNNER_TEMP="+runner,
	)
	if code != 0 {
		t.Fatalf("exit %d\nlog %s\noutput %s\nsummary %s", code, stdout, output, summary)
	}
	if !strings.Contains(output, "status=PASS") {
		t.Fatalf("output %q", output)
	}
	pin := headLine.FindString(stdout)
	if pin == "" || headLine.FindString(summary) != pin {
		t.Fatalf("log pin %q summary %q\nlog %s\nsummary %s", pin, headLine.FindString(summary), stdout, summary)
	}
	if !strings.Contains(stdout, "sdf verify --ledger") || !strings.Contains(stdout, "prefix matches") {
		t.Fatalf("log %s", stdout)
	}
	ledger := outputValue(output, "ledger-path")
	if ledger == "" {
		t.Fatalf("output %q", output)
	}
	bin := filepath.Join(runner, "sdf-verify-bin", "sdf")
	verify := exec.Command(bin, "audit", "verify", "--ledger", ledger, "--expect-prefix", pin)
	if out, err := verify.CombinedOutput(); err != nil {
		t.Fatalf("expect-prefix: %v\n%s", err, out)
	}

	f, err := os.OpenFile(ledger, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("X"), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	tampered := exec.Command(bin, "audit", "verify", "--ledger", ledger, "--expect-prefix", pin)
	out, err := tampered.CombinedOutput()
	if err == nil {
		t.Fatalf("tampered ledger exited 0\n%s", out)
	}
	if x, ok := err.(*exec.ExitError); !ok || x.ExitCode() == 0 {
		t.Fatalf("tampered ledger: %v\n%s", err, out)
	}
}

func TestActionYmlLedgerInputReadsNoSecret(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(actionDir(t), "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Contains(text, "secrets.") {
		t.Fatal("action.yml contains secrets.")
	}
	if !strings.Contains(text, "SDF_ACTION_LEDGER: ${{ inputs.ledger }}") {
		t.Fatal("verify step does not pass inputs.ledger")
	}
	if !strings.Contains(text, "default: \"false\"") {
		t.Fatal("ledger default is not false")
	}
}
