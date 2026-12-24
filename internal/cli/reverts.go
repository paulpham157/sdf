package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/outcome"
	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/summary"
)

const revertsUsage = "usage: sdf reverts --repo PATH [--db PATH] [--json]"

const revertWindow = 30 * 24 * time.Hour

type revertsDoc struct {
	Schema  string         `json:"schema"`
	Commits []revertCommit `json:"commits"`
}

type revertCommit struct {
	SHA          string `json:"sha"`
	SessionID    string `json:"session_id"`
	Reverted     bool   `json:"reverted"`
	Within30Days bool   `json:"within_30_days"`
}

func cmdReverts(args []string, stdout, stderr io.Writer) int {
	dbPath := implicitStorePath()
	repoPath := ""
	asJSON := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, revertsUsage)
			fmt.Fprintln(stdout, "")
			fmt.Fprintln(stdout, revertsHelp)
			return 0
		case arg == "--db" || strings.HasPrefix(arg, "--db="):
			v, ok := cliFlagValue(&i, args, arg, "--db")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf reverts: --db requires a value")
				return 2
			}
			dbPath = v
		case arg == "--repo" || strings.HasPrefix(arg, "--repo="):
			v, ok := cliFlagValue(&i, args, arg, "--repo")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf reverts: --repo requires a path")
				return 2
			}
			repoPath = v
		case arg == "--json":
			asJSON = true
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if repoPath == "" {
		fmt.Fprintln(stderr, revertsUsage)
		return 2
	}
	db, err := openReadOnly(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf reverts: %s\n", displayErr(err))
		return 1
	}
	labels, err := db.LoadSessionLabels()
	if err != nil {
		_ = db.Close()
		fmt.Fprintf(stderr, "sdf reverts: %s\n", displayErr(err))
		return 1
	}
	records, err := db.Load()
	_ = db.Close()
	if err != nil {
		fmt.Fprintf(stderr, "sdf reverts: %s\n", displayErr(err))
		return 1
	}
	labelled := map[string]bool{}
	for _, label := range labels {
		labelled[label.SessionID] = true
	}
	prices, err := pricing.ResolveCatalog("bundled")
	if err != nil {
		fmt.Fprintf(stderr, "sdf reverts: %s\n", displayErr(err))
		return 1
	}
	report := summary.SummarizeWith(records, false, prices)
	outcome.Attach(&report, outcome.Options{Repo: repoPath})

	history, err := readGitHistory(repoPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf reverts: %s\n", displayErr(err))
		return 1
	}

	doc := revertsDoc{Schema: "sdf.reverts/v1", Commits: []revertCommit{}}
	seen := map[string]bool{}
	for _, session := range report.Sessions {
		if !labelled[session.SessionID] || session.Outcome == nil || session.Outcome.Status != "linked" {
			continue
		}
		for _, commit := range session.Outcome.Commits {
			key := commit.SHA + "\x00" + session.SessionID
			if seen[key] {
				continue
			}
			seen[key] = true
			reverted, within := revertStatus(commit.SHA, commit.CommitterUnix, history)
			doc.Commits = append(doc.Commits, revertCommit{
				SHA:          commit.SHA,
				SessionID:    session.SessionID,
				Reverted:     reverted,
				Within30Days: within,
			})
		}
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			fmt.Fprintf(stderr, "sdf reverts: %s\n", displayErr(err))
			return 1
		}
		return 0
	}
	for _, row := range doc.Commits {
		fmt.Fprintf(stdout, "%s session_id=%s reverted=%t within_30_days=%t\n", row.SHA, row.SessionID, row.Reverted, row.Within30Days)
	}
	return 0
}

type gitHistoryCommit struct {
	SHA           string
	CommitterUnix int64
	Message       string
}

func readGitHistory(repo string) ([]gitHistoryCommit, error) {
	if strings.HasPrefix(repo, "-") {
		return nil, fmt.Errorf("refusing git directory %q", repo)
	}
	cmd := exec.Command("git", "-c", "safe.directory=*", "-C", repo, "log", "--all", "-z", "--pretty=format:%H%x1f%ct%x1f%B")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git: %s", msg)
	}
	var out []gitHistoryCommit
	for _, rec := range strings.Split(stdout.String(), "\x00") {
		rec = strings.TrimRight(rec, "\r\n")
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 3)
		if len(parts) < 3 {
			continue
		}
		var when int64
		fmt.Sscanf(parts[1], "%d", &when)
		out = append(out, gitHistoryCommit{
			SHA:           strings.ToLower(parts[0]),
			CommitterUnix: when,
			Message:       parts[2],
		})
	}
	return out, nil
}

func revertStatus(sha string, committerUnix int64, history []gitHistoryCommit) (bool, bool) {
	needle := "This reverts commit " + strings.ToLower(sha)
	for _, item := range history {
		if !strings.Contains(strings.ToLower(item.Message), strings.ToLower(needle)) {
			continue
		}
		within := false
		if committerUnix > 0 && item.CommitterUnix >= committerUnix {
			delta := time.Duration(item.CommitterUnix-committerUnix) * time.Second
			within = delta <= revertWindow
		} else if committerUnix == 0 {
			within = true
		}
		return true, within
	}
	return false, false
}
