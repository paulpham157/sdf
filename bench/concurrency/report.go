package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Host is the machine the numbers were measured on.
type Host struct {
	Go          string `json:"go"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	CPUs        int    `json:"cpus"`
	MaxProcs    int    `json:"gomaxprocs"`
	CPUModel    string `json:"cpu_model,omitempty"`
	MemTotalMiB int    `json:"mem_total_mib,omitempty"`
	TempFS      string `json:"temp_filesystem,omitempty"`
}

// Report is the JSON document the harness writes.
type Report struct {
	Harness          string         `json:"harness"`
	Host             Host           `json:"host"`
	DurationSec      float64        `json:"duration_s"`
	RecordsPerExport int            `json:"records_per_export"`
	ExportBytes      map[string]int `json:"export_bytes"`
	Assumptions      []string       `json:"assumptions"`
	Results          []Result       `json:"results"`
}

// Result is one measured cell.
type Result struct {
	Scenario      string              `json:"scenario"`
	Agents        int                 `json:"agents"`
	WallSec       float64             `json:"wall_s"`
	ServeCPUSec   float64             `json:"serve_cpu_s,omitempty"`
	DBBytes       int64               `json:"db_bytes,omitempty"`
	Group         int                 `json:"group,omitempty"`
	Synchronous   string              `json:"synchronous,omitempty"`
	RowsPerSec    float64             `json:"rows_per_s,omitempty"`
	CommitsPerSec float64             `json:"commits_per_s,omitempty"`
	Note          string              `json:"note,omitempty"`
	Ops           map[string]*samples `json:"-"`
	Flat          map[string]Op       `json:"ops"`
	wall          time.Duration
}

// Op is one operation's counters and latency. Percentiles cover every
// finished attempt. ok_per_s and ok_p50_ms / ok_p99_ms cover successes.
type Op struct {
	Attempts    int     `json:"attempts"`
	OK          int     `json:"ok"`
	Locked      int     `json:"locked,omitempty"`
	Timeout     int     `json:"timeout,omitempty"`
	HTTP429     int     `json:"http_429,omitempty"`
	HTTP503     int     `json:"http_503,omitempty"`
	HTTP5xx     int     `json:"http_5xx,omitempty"`
	Unavailable int     `json:"unavailable,omitempty"`
	Other       int     `json:"other,omitempty"`
	Example     string  `json:"example_error,omitempty"`
	OKPerSec    float64 `json:"ok_per_s"`
	P50ms       float64 `json:"p50_ms"`
	P95ms       float64 `json:"p95_ms"`
	P99ms       float64 `json:"p99_ms"`
	OKP50ms     float64 `json:"ok_p50_ms,omitempty"`
	OKP99ms     float64 `json:"ok_p99_ms,omitempty"`
}

func (r *Result) finalize() {
	if r.Flat == nil {
		r.Flat = map[string]Op{}
	}
	if r.wall > 0 {
		r.WallSec = r.wall.Seconds()
	}
	for name, s := range r.Ops {
		if s == nil {
			continue
		}
		op := s.op(r.wall)
		if op.Attempts == 0 {
			continue
		}
		r.Flat[name] = op
	}
}

func (r Report) writeJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func (r Report) writeTable(w io.Writer) {
	fmt.Fprintf(w, "host %s %s/%s cpus=%d gomaxprocs=%d mem=%dMiB fs=%s model=%s\n",
		r.Host.Go, r.Host.OS, r.Host.Arch, r.Host.CPUs, r.Host.MaxProcs, r.Host.MemTotalMiB, r.Host.TempFS, r.Host.CPUModel)
	fmt.Fprintln(w, "scenario\tagents\top\tok/s\tp50_ms\tp95_ms\tp99_ms\tok_p50_ms\tlocked\ttimeout\t429\t503\t5xx\tunavail\tother\trows/s\tcommits/s\tserve_cpu_s")
	for _, res := range r.Results {
		names := make([]string, 0, len(res.Flat))
		for name := range res.Flat {
			names = append(names, name)
		}
		sort.Strings(names)
		if len(names) == 0 {
			fmt.Fprintf(w, "%s\t%d\t-\t0\t-\t-\t-\t-\t0\t0\t0\t0\t0\t0\t0\t%s\t%s\t%s\n",
				label(res), res.Agents, fnum(res.RowsPerSec), fnum(res.CommitsPerSec), fnum(res.ServeCPUSec))
			continue
		}
		for _, name := range names {
			op := res.Flat[name]
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\n",
				label(res), res.Agents, name,
				fnum(op.OKPerSec), fnum(op.P50ms), fnum(op.P95ms), fnum(op.P99ms), fnum(op.OKP50ms),
				op.Locked, op.Timeout, op.HTTP429, op.HTTP503, op.HTTP5xx, op.Unavailable, op.Other,
				fnum(res.RowsPerSec), fnum(res.CommitsPerSec), fnum(res.ServeCPUSec))
		}
	}
}

func label(res Result) string {
	if res.Scenario == "group-commit" {
		return fmt.Sprintf("group-commit/%s/x%d", res.Synchronous, res.Group)
	}
	return res.Scenario
}

func fnum(v float64) string {
	if v == 0 {
		return "0"
	}
	s := fmt.Sprintf("%.2f", v)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}
