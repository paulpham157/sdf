// Command concurrency measures one machine running many coding agents
// against one SQLite file.
//
// It does not change sdf. It starts the real binary for `sdf serve`,
// `sdf decision add`, `sdf hook stop`, and `sdf decision brief`, and it
// posts OTLP/HTTP batches at that server. A separate in-process section
// times store.Insert, open cost, and grouped commits.
//
//	go run ./bench/concurrency -duration 3s -out /tmp/sdf-concurrency.json
//
// The default matrix is N = 4, 8, 16, 32, 64, 128 for otlp, otlp-raised,
// cli, mixed, and paced, then the in-process section. otlp uses the
// default connection caps. otlp-raised lifts them. See the assumptions
// in the JSON for what each cell includes.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("concurrency", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	duration := fs.Duration("duration", 3*time.Second, "timed window for each process cell and each in-process insert loop")
	agentsFlag := fs.String("n", "4,8,16,32,64,128", "comma-separated agent counts")
	scenariosFlag := fs.String("scenarios", "otlp,otlp-raised,cli,mixed,paced,micro", "comma-separated scenarios")
	binFlag := fs.String("bin", "", "sdf binary to use; empty builds one with CGO_ENABLED=0")
	outFlag := fs.String("out", "", "write the JSON report to this path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	agents, err := parseAgents(*agentsFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	scenarios, micro, err := parseScenarios(*scenariosFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if *duration <= 0 {
		fmt.Fprintln(os.Stderr, "duration must be positive")
		return 2
	}

	root, err := moduleRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	bin := *binFlag
	var cleanup func()
	if bin == "" {
		bin, cleanup, err = buildBinary(root)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer cleanup()
	}
	bodies, err := buildExports()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	rep := Report{
		Harness:          "bench/concurrency",
		Host:             hostInfo(),
		DurationSec:      duration.Seconds(),
		RecordsPerExport: recordsPerExport,
		ExportBytes: map[string]int{
			"traces":  len(bodies.traces),
			"logs":    len(bodies.logs),
			"metrics": len(bodies.metrics),
		},
		Assumptions: assumptions(),
	}
	rep.Host.TempFS = tempFS(os.TempDir())

	for _, sc := range scenarios {
		for _, n := range agents {
			fmt.Fprintf(os.Stderr, "running %s agents=%d\n", sc.name, n)
			res, err := runCell(cell{
				bin:      bin,
				mode:     sc.mode,
				agents:   n,
				duration: *duration,
				raised:   sc.raised,
				bodies:   bodies,
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s agents=%d: %v\n", sc.name, n, err)
				return 1
			}
			res.finalize()
			rep.Results = append(rep.Results, res)
			rep.writeTable(os.Stdout)
		}
	}
	if micro {
		fmt.Fprintln(os.Stderr, "running micro")
		rows, err := runMicro(bin, *duration)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		for i := range rows {
			rows[i].finalize()
			rep.Results = append(rep.Results, rows[i])
		}
	}
	rep.writeTable(os.Stdout)
	if *outFlag != "" {
		f, err := os.Create(*outFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		err = rep.writeJSON(f)
		cerr := f.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if cerr != nil {
			fmt.Fprintln(os.Stderr, cerr)
			return 1
		}
		fmt.Fprintf(os.Stderr, "wrote %s\n", *outFlag)
	}
	return 0
}

type scenario struct {
	name   string
	mode   processMode
	raised bool
}

func parseScenarios(s string) ([]scenario, bool, error) {
	var out []scenario
	micro := false
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		switch part {
		case "otlp":
			out = append(out, scenario{name: part, mode: modeOTLP})
		case "otlp-raised":
			out = append(out, scenario{name: part, mode: modeOTLP, raised: true})
		case "cli":
			out = append(out, scenario{name: part, mode: modeCLI})
		case "mixed":
			out = append(out, scenario{name: part, mode: modeMixed})
		case "paced":
			out = append(out, scenario{name: part, mode: modePaced})
		case "micro":
			micro = true
		default:
			return nil, false, fmt.Errorf("unknown scenario %q", part)
		}
	}
	if len(out) == 0 && !micro {
		return nil, false, fmt.Errorf("no scenarios")
	}
	return out, micro, nil
}

func parseAgents(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("agent count %q", part)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no agent counts")
	}
	return out, nil
}

func assumptions() []string {
	return []string{
		"Each OTLP request is one signal (traces, logs, or metrics), " + strconv.Itoa(recordsPerExport) + " records, protobuf, keep-alive, one connection per agent.",
		"otlp and paced use sdf serve defaults on --host 127.0.0.1. That loopback bind does not apply the per-address cap. The total cap stays 128, so a 129th keep-alive is HTTP 503. otlp-raised sets --max-conns and --max-conns-per-ip to 4096, which still applies the per-address cap because the flag is set.",
		"The harness starts sdf serve, which is HTTP only. gRPC and the UI are sdf-server and are not running.",
		"decision add passes --decided-by benchuser. The decision-add-identity cell is the one run that omits it and pays for the gh and git lookup.",
		"hook stop exits 0 when the store cannot be read, so a locked hook is not visible. Its latency is process start plus the open.",
		"brief exits 0 and prints the unavailable line when the read fails. Those attempts are counted as unavailable.",
		"A fresh database is created per cell, with 32 seeded decisions. This is not a large store.",
		"paced posts one export per agent every 500ms. otlp, otlp-raised, and mixed post as fast as the server accepts.",
		"mixed runs one brief, one decision add, and one hook stop per agent at the start, together, while OTLP saturates.",
		"cli loops those three commands and does not start sdf serve. The processes are the writers.",
		"After HTTP 429 or 503 the harness waits 20ms. The receiver asks for Retry-After: 1, which a real exporter would honour.",
		"The lock probe times BEGIN IMMEDIATE and then ROLLBACK, at most once per 20ms. It is an extra writer. The read probe is a point read on a read-only connection.",
		"Client and CLI timeouts are 7s. The store busy_timeout is 5s.",
		"store.Open already sets synchronous=NORMAL under WAL. The FULL rows are a raw connection on the same schema, not a production flag.",
		"group-commit is raw SQL, not store.Insert and not HTTP. One commit covers group exports of 8 rows plus the records_revision update.",
	}
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found from %s", dir)
		}
		dir = parent
	}
}

func buildBinary(root string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "sdf-bench-bin-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	bin := filepath.Join(dir, "sdf")
	cmd := exec.Command("go", "build", "-trimpath", "-o", bin, "./cmd/sdf")
	cmd.Dir = root
	cmd.Env = cgoEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("go build: %w\n%s", err, out)
	}
	return bin, cleanup, nil
}
