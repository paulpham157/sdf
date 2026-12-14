package setup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Pi's agent_before_settle handlers chain: a returned entries list replaces
// the proposal so far, so the reminder must keep the entries earlier
// handlers proposed (docs.pi.dev extensions, agent_before_settle). A fake
// sdf on PATH returns the block; node runs the generated extension.
func TestPiStopReminderKeepsEarlierEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake sdf is a shell script")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"continue\":true,\"entries\":[{\"type\":\"custom_message\",\"customType\":\"sdf-decision-reminder\",\"content\":\"r\",\"display\":false}]}'\n"
	if err := os.WriteFile(filepath.Join(bin, "sdf"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(dir, "pi.mjs")
	if err := os.WriteFile(module, []byte(piExtension("http://127.0.0.1:1/v1/sessions")), 0o600); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(dir, "run.mjs")
	script := `globalThis.fetch = () => Promise.resolve()
const mod = await import(process.argv[2])
const handlers = {}
mod.default({ sessionManager: { getSessionId: () => "s1" }, on: (name, fn) => { handlers[name] = fn } })
const prior = { type: "custom", customType: "other-extension", data: {} }
const out = await handlers.agent_before_settle({ entries: [prior], continue: false }, {})
console.log(JSON.stringify(out))
`
	if err := os.WriteFile(driver, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, driver, module)
	cmd.Env = hookEnv("PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v %s", err, stderr.String())
	}
	got := strings.TrimSpace(string(out))
	want := `{"continue":true,"entries":[{"type":"custom","customType":"other-extension","data":{}},{"type":"custom_message","customType":"sdf-decision-reminder","content":"r","display":false}]}`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// Pi awaits the handler. spawnSync blocks the event loop, so a timer in
// the same process cannot observe an in-flight post. The open waits out
// a short sleep inside sdf, and the close waits out the spawnSync timeout
// when sdf never exits.
func TestPiSessionPostAwaitsTheRequest(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	module := filepath.Join(dir, "pi.mjs")
	if err := os.WriteFile(module, []byte(piExtension("http://127.0.0.1:1/v1/sessions")), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// The stub restores a PATH that can find sleep. A stub-only PATH
	// cannot, and the wait would return at once. The first call pauses,
	// the second does not exit, and a reload must not call sdf at all.
	logPath := filepath.Join(dir, "stub.log")
	stub := "#!/bin/sh\n" +
		"export PATH=" + shQuote(os.Getenv("PATH")) + "\n" +
		"printf '%s\\n' \"$*\" >> " + shQuote(logPath) + "\n" +
		"n=$(wc -l < " + shQuote(logPath) + ")\n" +
		"if [ \"$n\" -eq 1 ]; then sleep 0.4; exit 0; fi\n" +
		"sleep 30\n"
	if err := os.WriteFile(filepath.Join(bin, "sdf"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(dir, "run.mjs")
	script := `const mod = await import(process.argv[2])
const handlers = {}
mod.default({ sessionManager: { getSessionId: () => "s1" }, on: (name, fn) => { handlers[name] = fn } })
const t0 = Date.now()
await handlers.session_start({ reason: "startup" })
const open = Date.now() - t0
const t1 = Date.now()
await handlers.session_shutdown({ reason: "quit" })
const close = Date.now() - t1
const t2 = Date.now()
const skipped = await handlers.session_shutdown({ reason: "reload" })
const reload = Date.now() - t2
console.log(JSON.stringify({ open, close, reload, skipped: skipped === undefined }))
`
	if err := os.WriteFile(driver, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, driver, module)
	cmd.Env = hookEnv("PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		logBody, _ := os.ReadFile(logPath)
		t.Fatalf("%v %s\nstub log:\n%s", err, stderr.String(), logBody)
	}
	got := strings.TrimSpace(string(out))
	var parsed struct {
		Open    int  `json:"open"`
		Close   int  `json:"close"`
		Reload  int  `json:"reload"`
		Skipped bool `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("%v %s", err, got)
	}
	logBody, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(logBody), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "hook emit session --url http://127.0.0.1:1/v1/sessions" || lines[1] != lines[0] {
		t.Fatalf("stub calls %q", lines)
	}
	if !parsed.Skipped || parsed.Open < 300 || parsed.Open > 1500 || parsed.Close < 800 || parsed.Close > 4000 || parsed.Reload > 200 {
		t.Fatalf("timings %+v in %s", parsed, got)
	}
}
