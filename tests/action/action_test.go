// Package action tests the scripts of .github/actions/sdf-verify the way a
// runner calls them: GITHUB_ACTION_PATH, RUNNER_TEMP, GITHUB_OUTPUT, and
// GITHUB_STEP_SUMMARY set, inputs as SDF_* variables, and a subject
// repository cloned from a "remote" so origin/<base> exists.
package action

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/ledger"
	_ "modernc.org/sqlite"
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
		"SDF_ACTION_LEDGER":    true,
		"SDF_BIN":              true,
		"SDF_LEDGER":           true,
		"GITHUB_OUTPUT":        true,
		"GITHUB_STEP_SUMMARY":  true,
		"RUNNER_TEMP":          true,
		"GITHUB_ACTION_PATH":   true,
		"GITHUB_REPOSITORY":    true,
		"GITHUB_SHA":           true,
		"GITHUB_RUN_ID":        true,
		"SDF_TEST_VERIFY_EXIT": true,
		"REAL_SDF":             true,
		"REAL_GO":              true,
	}
	override := map[string]string{
		"GITHUB_OUTPUT":       outFile,
		"GITHUB_STEP_SUMMARY": summary,
	}
	for _, e := range extra {
		k, v, _ := strings.Cut(e, "=")
		override[k] = v
	}
	env := make([]string, 0, len(os.Environ())+len(override))
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if drop[k] {
			continue
		}
		if _, ok := override[k]; ok {
			continue
		}
		env = append(env, e)
	}
	for k, v := range override {
		env = append(env, k+"="+v)
	}
	return env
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
	for _, extra := range [][]string{nil, {"SDF_ACTION_LEDGER=false"}, {"SDF_ACTION_LEDGER=False"}, {"SDF_ACTION_LEDGER=FALSE"}, {"SDF_ACTION_LEDGER="}} {
		stdout, output, summary, code := runVerify(t, extra...)
		if code != 3 || stdout != deprecatedStdout || output != deprecatedOutput || summary != deprecatedSummary {
			t.Fatalf("extra %v:\nexit %d\nstdout %q\noutput %q\nsummary %q", extra, code, stdout, output, summary)
		}
	}
}

func TestLedgerRejectsUnrecognizedValue(t *testing.T) {
	need(t, "bash")
	for _, v := range []string{"1", "yes", "YES", "true ", "no"} {
		stdout, output, summary, code := runVerify(t, "SDF_ACTION_LEDGER="+v)
		if code != 3 || !strings.Contains(output, "status=ERROR") || !strings.Contains(stdout, "ledger must be true or false") || strings.Contains(stdout, "no longer runs the task exam") {
			t.Fatalf("value %q:\nexit %d\nstdout %q\noutput %q\nsummary %q", v, code, stdout, output, summary)
		}
	}
}

// Exit 0 from sdf verify --ledger is PASS. Exit 1 is FAIL. The built
// binary is a test stand-in produced by a fake go on PATH. SDF_BIN stays
// ignored.
func TestLedgerVerifyExitMapsToPassAndFail(t *testing.T) {
	need(t, "bash", "go")
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(actionDir(t), "..", "..", "..")
	realSdf := filepath.Join(t.TempDir(), "sdf")
	build := exec.Command(realGo, "build", "-o", realSdf, "./cmd/sdf")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build sdf: %v\n%s", err, out)
	}
	canary := filepath.Join(t.TempDir(), "not-sdf")
	if err := os.WriteFile(canary, []byte("#!/bin/sh\necho PWNED\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	action := actionDir(t)
	for _, tc := range []struct {
		exit   string
		status string
		code   int
		ledger string
	}{
		{"0", "status=PASS", 0, "TRUE"},
		{"1", "status=FAIL", 1, "True"},
	} {
		t.Run("exit-"+tc.exit, func(t *testing.T) {
			fake := filepath.Join(t.TempDir(), "go")
			if err := os.WriteFile(fake, []byte(fakeGo), 0o755); err != nil {
				t.Fatal(err)
			}
			runner := t.TempDir()
			stdout, output, summary, code := runVerify(t,
				"SDF_ACTION_LEDGER="+tc.ledger,
				"GITHUB_ACTION_PATH="+action,
				"RUNNER_TEMP="+runner,
				"GITHUB_REPOSITORY=paulpham157/sdf",
				"GITHUB_SHA=0123456789abcdef0123456789abcdef01234567",
				"GITHUB_RUN_ID=410",
				"SDF_BIN="+canary,
				"SDF_TEST_VERIFY_EXIT="+tc.exit,
				"REAL_SDF="+realSdf,
				"REAL_GO="+realGo,
				"PATH="+filepath.Dir(fake)+string(os.PathListSeparator)+os.Getenv("PATH"),
			)
			if strings.Contains(stdout, "PWNED") {
				t.Fatal("SDF_BIN was executed")
			}
			if code != tc.code || !strings.Contains(output, tc.status) || strings.Contains(output, "status=ERROR") {
				t.Fatalf("exit %d output %q\nlog %s\nsummary %s", code, output, stdout, summary)
			}
			if pin := headLine.FindString(stdout); pin == "" || headLine.FindString(summary) != pin {
				t.Fatalf("pin log %q summary %q\nlog %s", pin, headLine.FindString(summary), stdout)
			}
			if !strings.Contains(stdout, "sdf verify --ledger exited "+tc.exit) || !strings.Contains(stdout, "prefix matches") {
				t.Fatalf("log %s", stdout)
			}
			if tc.exit == "0" && strings.Contains(stdout, "::warning") {
				t.Fatalf("PASS logged a warning\n%s", stdout)
			}
			if tc.exit == "1" && !strings.Contains(stdout, "::warning title=sdf verify::sdf verify --ledger exited 1; status is not PASS") {
				t.Fatalf("log %s", stdout)
			}
		})
	}
}

const fakeGo = `#!/bin/sh
set -eu
if [ "${1:-}" = "build" ]; then
  out=""
  prev=""
  for arg in "$@"; do
    if [ "$prev" = "-o" ]; then
      out=$arg
    fi
    prev=$arg
  done
  if [ -z "$out" ]; then
    echo "fake go: build without -o" >&2
    exit 1
  fi
  cat > "$out" << 'END'
#!/bin/sh
if [ "${1:-}" = "verify" ]; then
  exit "${SDF_TEST_VERIFY_EXIT:?}"
fi
exec "$REAL_SDF" "$@"
END
  chmod +x "$out"
  exit 0
fi
exec "$REAL_GO" "$@"
`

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

// ledger true prints sdf audit head to the log and the job summary.
// This release's sdf verify --ledger exits 2, so the step is ERROR, not PASS.
// The printed pin matches. A rewritten payload, a deleted seq 1, and a wrong
// prefix hash each make sdf audit verify --expect-prefix exit 1.
func TestLedgerTruePinsHead(t *testing.T) {
	need(t, "bash", "go")
	action := actionDir(t)
	runner := t.TempDir()
	canary := filepath.Join(t.TempDir(), "not-sdf")
	if err := os.WriteFile(canary, []byte("#!/bin/sh\necho PWNED\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	const (
		repo  = "paulpham157/sdf"
		sha   = "0123456789abcdef0123456789abcdef01234567"
		runID = "410"
	)
	stdout, output, summary, code := runVerify(t,
		"SDF_ACTION_LEDGER=true",
		"GITHUB_ACTION_PATH="+action,
		"RUNNER_TEMP="+runner,
		"GITHUB_REPOSITORY="+repo,
		"GITHUB_SHA="+sha,
		"GITHUB_RUN_ID="+runID,
		"SDF_BIN="+canary,
	)
	if code != 3 {
		t.Fatalf("exit %d\nlog %s\noutput %s\nsummary %s", code, stdout, output, summary)
	}
	if strings.Contains(stdout, "PWNED") {
		t.Fatal("SDF_BIN was executed")
	}
	if !strings.Contains(output, "status=ERROR") || strings.Contains(output, "status=PASS") {
		t.Fatalf("output %q", output)
	}
	if !strings.Contains(stdout, "::warning title=sdf verify::sdf verify --ledger exited 2; status is not PASS") {
		t.Fatalf("log %s", stdout)
	}
	pin := headLine.FindString(stdout)
	if pin == "" || headLine.FindString(summary) != pin {
		t.Fatalf("log pin %q summary %q\nlog %s\nsummary %s", pin, headLine.FindString(summary), stdout, summary)
	}
	if !strings.Contains(stdout, "sdf verify --ledger exited 2") || !strings.Contains(stdout, "prefix matches") {
		t.Fatalf("log %s", stdout)
	}
	ledgerPath := outputValue(output, "ledger-path")
	if ledgerPath == "" {
		t.Fatalf("output %q", output)
	}
	assertJobPayload(t, ledgerPath, repo, sha, runID)
	bin := filepath.Join(runner, "sdf-verify-bin", "sdf")
	if got := auditPrefix(t, bin, ledgerPath, pin); got != 0 {
		t.Fatalf("expect-prefix exit %d", got)
	}

	rewritten := copyLedger(t, ledgerPath)
	execSQL(t, rewritten, `UPDATE ledger_entries SET payload = '{"record":"rewritten"}' WHERE seq = 1`)
	if got := auditPrefix(t, bin, rewritten, pin); got != 1 {
		t.Fatalf("rewritten payload exit %d, want 1", got)
	}

	deleted := copyLedger(t, ledgerPath)
	execSQL(t, deleted, `DELETE FROM ledger_entries WHERE seq = 1`)
	if got := auditPrefix(t, bin, deleted, pin); got != 1 {
		t.Fatalf("deleted seq 1 exit %d, want 1", got)
	}

	wrong := wrongHashPin(t, pin)
	if got := auditPrefix(t, bin, ledgerPath, wrong); got != 1 {
		t.Fatalf("wrong prefix %q exit %d, want 1", wrong, got)
	}
}

func assertJobPayload(t *testing.T, path, repo, sha, runID string) {
	t.Helper()
	s, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	raw, _, err := s.Get(context.Background(), "sdf.evidence/v1", "github-action-job")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Repository string `json:"github_repository"`
		RunID      string `json:"github_run_id"`
		SHA        string `json:"github_sha"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Repository != repo || doc.SHA != sha || doc.RunID != runID {
		t.Fatalf("payload %s", raw)
	}
}

func copyLedger(t *testing.T, src string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "ledger.db")
	for _, suf := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(src + suf)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		if err := os.WriteFile(dst+suf, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

func execSQL(t *testing.T, path, stmt string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
}

func auditPrefix(t *testing.T, bin, ledgerPath, pin string) int {
	t.Helper()
	cmd := exec.Command(bin, "audit", "verify", "--ledger", ledgerPath, "--expect-prefix", pin)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0
	}
	x, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("%v\n%s", err, out)
	}
	if x.ExitCode() == 0 {
		t.Fatalf("exit 0\n%s", out)
	}
	return x.ExitCode()
}

func wrongHashPin(t *testing.T, pin string) string {
	t.Helper()
	fields := strings.Fields(pin)
	if len(fields) != 4 || fields[0] != "seq" || fields[2] != "entry_hash" {
		t.Fatalf("pin %q", pin)
	}
	hash := fields[3]
	last := hash[len(hash)-1]
	flip := byte('0')
	if last == '0' {
		flip = '1'
	}
	return fields[1] + ":" + hash[:len(hash)-1] + string(flip)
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
