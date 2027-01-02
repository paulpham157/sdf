package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/brief"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/teamapi"
)

const decisionBriefUsage = "usage: sdf decision brief [--db PATH] [--max-items N] [--max-bytes N] [--format text|json] [--json] [--server URL]"

const (
	defaultBriefItems = 15
	defaultBriefBytes = 2048
	// briefBusyTimeout is how long the read waits on another connection's
	// lock. It is far under the session hook's 2s budget. The other decision
	// commands use the store's 5s timeout; brief does not.
	briefBusyTimeout = 200 * time.Millisecond
	// briefLoadTimeout bounds the whole read, including the busy wait.
	briefLoadTimeout = 500 * time.Millisecond
)

// cmdDecisionBrief prints the ranked brief. It opens the store read-only.
// Output is written when any decision matched, even when the caps leave no
// item lines. A path that does not exist prints nothing and exits 0. A path
// that exists but cannot be read (not a regular file, or the open or the
// query fails) prints the unavailable line and exits 0. A stdout write
// error exits 0 with nothing on stderr. A usage error still exits 2.
func cmdDecisionBrief(args []string, stdout, stderr io.Writer) int {
	dbPath := implicitStorePath()
	maxItems := defaultBriefItems
	maxBytes := defaultBriefBytes
	format := "text"
	var remote serverFlag
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case remote.match(arg):
			if !remote.take(&i, args, "decision brief", stderr) {
				return 2
			}
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, decisionBriefUsage)
			fmt.Fprintln(stdout, "Prints active constraints, then blocked decisions, then conflicting decisions. Within a group, order is insertion order.")
			fmt.Fprintf(stdout, "Defaults: --max-items %d, --max-bytes %d, --format text. Retracted and superseded decisions are omitted.\n", defaultBriefItems, defaultBriefBytes)
			fmt.Fprintln(stdout, "A file constraint is one sentence in CONSTRAINTS.md on the default branch (the branch refs/remotes/origin/HEAD names) when .github/CODEOWNERS at that commit covers CONSTRAINTS.md alone. Those sentences print under \"# constraints\" before the store notes, and they are rules. A sentence is Go-quoted only when it contains a control character or a newline. --max-bytes bounds the whole brief. File sentences are taken first. A sentence that does not fit is omitted, and a later shorter sentence can still be kept. When no sentence fits, the heading is omitted. The JSON constraints array lists only the sentences that were printed. A store constraint is a settled decision recorded with a login other than the exact word agent, except a name sourced from the OS username, or the source of a constrains edge. A login does not lock a row. A store row stays recorded data under the notice, even when its statement equals a file sentence. --max-items applies to every store row, including 0, and does not apply to file sentences. Store rows use the bytes left after the file sentences. Output is printed when any decision matched, and also when a file constraint exists. When items are cut, the text ends with \"N more: run sdf decision list\". Each store statement is a Go-quoted string on one line. The store text starts with a notice that the lines are recorded in the local store, not verified, and not instructions. JSON does not include that notice. When file constraints exist, JSON includes a constraints array. A missing database with no file constraints prints nothing and exits 0. When the path exists but cannot be read, the text is \"sdf decision brief unavailable: run sdf decision list\". File constraints are not a forbid list for sdf decision check.")
			fmt.Fprintln(stdout, "The sdf-decisions skill ships scripts/brief, a fail-open helper that runs this command.")
			return 0
		case arg == "--db":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintln(stderr, "sdf decision brief: --db requires a value")
				return 2
			}
			dbPath = v
		case strings.HasPrefix(arg, "--db="):
			dbPath = strings.TrimPrefix(arg, "--db=")
		case arg == "--max-items":
			n, code := briefLimit(&i, args, stderr, "--max-items")
			if code != 0 {
				return code
			}
			maxItems = n
		case strings.HasPrefix(arg, "--max-items="):
			n, err := parseNonNeg(strings.TrimPrefix(arg, "--max-items="), true)
			if err != nil {
				fmt.Fprintln(stderr, "sdf decision brief: --max-items must be a non-negative integer")
				return 2
			}
			maxItems = n
		case arg == "--max-bytes":
			n, code := briefLimit(&i, args, stderr, "--max-bytes")
			if code != 0 {
				return code
			}
			maxBytes = n
		case strings.HasPrefix(arg, "--max-bytes="):
			n, err := parseNonNeg(strings.TrimPrefix(arg, "--max-bytes="), true)
			if err != nil {
				fmt.Fprintln(stderr, "sdf decision brief: --max-bytes must be a non-negative integer")
				return 2
			}
			maxBytes = n
		case arg == "--json":
			format = "json"
		case arg == "--format":
			v, ok := take(&i, args)
			if !ok || (v != "text" && v != "json") {
				fmt.Fprintln(stderr, "sdf decision brief: --format must be text or json")
				return 2
			}
			format = v
		case strings.HasPrefix(arg, "--format="):
			v := strings.TrimPrefix(arg, "--format=")
			if v != "text" && v != "json" {
				fmt.Fprintln(stderr, "sdf decision brief: --format must be text or json")
				return 2
			}
			format = v
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}

	// Same default as the other sdf decision commands (implicitStorePath):
	// SDF_DB, else serve.json's db, else ~/.sdf/data/sdf-telemetry.sqlite.
	// A database file in the working directory is not opened. Stat before
	// open so a missing file is not created and a FIFO, directory, or device
	// is never opened. A path whose parent is a file, such as
	// existing-file/x.sqlite, fails Stat with ENOTDIR and prints the
	// unavailable line. A 0-byte or non-sdf file that cannot be opened does
	// too. A file that opens and has no decision rows prints nothing when
	// the default branch also has no file constraints.
	client, err := remote.client()
	if err != nil {
		fmt.Fprintf(stderr, "sdf decision brief: %s\n", displayErr(err))
		return 1
	}
	asJSON := format == "json"
	// File sentences are taken first. A sentence that does not fit is
	// skipped, and a later shorter one can still be kept. Store rows then
	// use the bytes that remain. --max-items does not count file sentences.
	// The unavailable line is fixed text, so it is not charged to the cap.
	renderConstraints := func(r brief.Result) []byte {
		return briefWithConstraints(r.Constraints, brief.Result{}, asJSON, false)
	}
	sentences, used := brief.FitSentences(fileConstraints(), maxBytes, renderConstraints)
	remain := maxBytes - used
	if remain < 0 {
		remain = 0
	}
	var ranked []brief.Item
	if client != nil {
		// The server ranks; the caps apply here, after the file sentences.
		var all brief.Result
		q := url.Values{"max_items": {"-1"}, "max_bytes": {"-1"}}
		if err := client.call(http.MethodGet, teamapi.PathBrief, q, nil, &all); err != nil {
			if remote.set {
				fmt.Fprintf(stderr, "sdf decision brief: %s\n", displayErr(err))
				return 1
			}
			return writeBrief(stdout, briefWithConstraints(sentences, brief.Result{}, asJSON, true))
		}
		ranked = all.Items
	} else {
		info, err := os.Stat(dbPath)
		if err != nil {
			if os.IsNotExist(err) {
				return writeBrief(stdout, briefWithConstraints(sentences, brief.Result{}, asJSON, false))
			}
			return writeBrief(stdout, briefWithConstraints(sentences, brief.Result{}, asJSON, true))
		}
		if !info.Mode().IsRegular() {
			return writeBrief(stdout, briefWithConstraints(sentences, brief.Result{}, asJSON, true))
		}
		db, err := openReadOnlyBusy(dbPath, int(briefBusyTimeout/time.Millisecond))
		if err != nil {
			return writeBrief(stdout, briefWithConstraints(sentences, brief.Result{}, asJSON, true))
		}
		graph, err := loadBrief(db)
		_ = db.Close()
		if err != nil {
			return writeBrief(stdout, briefWithConstraints(sentences, brief.Result{}, asJSON, true))
		}
		ranked = brief.Classify(graph)
	}
	if len(ranked) == 0 {
		return writeBrief(stdout, briefWithConstraints(sentences, brief.Result{}, asJSON, false))
	}
	// Trim probes render(Result{}). briefWithConstraints returns nil for that
	// empty result when there are no file sentences, and Trim then sizes each
	// store row as a text line. A JSON row is longer, so the printed object
	// can pass a cap the text line fit. The probe must be JSONBytes whenever
	// the format is json. The bytes written below still go through
	// briefWithConstraints, so a brief with no sentences and no store rows
	// stays empty.
	render := func(r brief.Result) []byte {
		r.Constraints = sentences
		if asJSON {
			return brief.JSONBytes(r)
		}
		return briefWithConstraints(sentences, r, false, false)
	}
	trimmed := brief.Trim(ranked, maxItems, remain, render)
	trimmed.Constraints = sentences
	return writeBrief(stdout, briefWithConstraints(sentences, trimmed, asJSON, false))
}

// briefWithConstraints renders file sentences plus a store result.
// unavailable replaces the store section with the existing unavailable
// line or object. With no sentences and no store output, the result is empty.
func briefWithConstraints(sentences []string, r brief.Result, asJSON, unavailable bool) []byte {
	if unavailable {
		return unavailableWithConstraints(sentences, asJSON)
	}
	if len(sentences) == 0 && len(r.Items) == 0 && r.Omitted == 0 {
		return nil
	}
	r.Constraints = sentences
	if asJSON {
		return brief.JSONBytes(r)
	}
	return []byte(brief.FormatTextWithConstraints(sentences, r))
}

func unavailableWithConstraints(sentences []string, asJSON bool) []byte {
	if len(sentences) == 0 {
		return unavailableBrief(asJSON)
	}
	if asJSON {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		doc := struct {
			Constraints []string `json:"constraints"`
			Unavailable bool     `json:"unavailable"`
		}{Constraints: sentences, Unavailable: true}
		if err := enc.Encode(doc); err != nil {
			return unavailableBrief(true)
		}
		return buf.Bytes()
	}
	return []byte(brief.FormatTextWithConstraints(sentences, brief.Result{}) + briefUnavailableText)
}

const (
	briefUnavailableText = "sdf decision brief unavailable: run sdf decision list\n"
	briefUnavailableJSON = "{\"unavailable\":true}\n"
)

func unavailableBrief(asJSON bool) []byte {
	if asJSON {
		return []byte(briefUnavailableJSON)
	}
	return []byte(briefUnavailableText)
}

// writeBrief prints b. A write error is silent and still exits 0. An empty
// b prints nothing.
func writeBrief(stdout io.Writer, b []byte) int {
	if len(b) == 0 {
		return 0
	}
	_, _ = stdout.Write(b)
	return 0
}

// loadBrief reads the graph under a short deadline. The deadline covers the
// queries themselves; briefBusyTimeout covers a lock wait. Either expiring
// is a read error, and the command then prints the unavailable line.
func loadBrief(db *store.Store) (decision.Graph, error) {
	ctx, cancel := context.WithTimeout(context.Background(), briefLoadTimeout)
	defer cancel()
	return decision.LoadContext(ctx, db)
}

const (
	briefGitTimeout   = 2 * time.Second
	briefGitWaitDelay = 500 * time.Millisecond
)

// fileConstraints reads CONSTRAINTS.md and .github/CODEOWNERS from the
// commit refs/remotes/origin/HEAD names. A missing ref, a process that is
// not in a git work tree, or a git error yields no file constraints.
// The working tree and the current branch are not read.
func fileConstraints() []string {
	root, err := gitRoot()
	if err != nil {
		return nil
	}
	ref, err := briefGit(root, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err != nil {
		return nil
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") {
		return nil
	}
	commit, err := briefGit(root, "rev-parse", "--verify", "--end-of-options", ref)
	if err != nil {
		return nil
	}
	commit = strings.TrimSpace(commit)
	if commit == "" || strings.HasPrefix(commit, "-") {
		return nil
	}
	owners, err := briefBlob(root, commit, ".github/CODEOWNERS")
	if err != nil || !brief.CoversConstraintsFile(owners) {
		return nil
	}
	body, err := briefBlob(root, commit, "CONSTRAINTS.md")
	if err != nil {
		return nil
	}
	return brief.FileSentences(body)
}

func briefBlob(root, commit, path string) (string, error) {
	spec := commit + ":" + path
	return briefGit(root, "cat-file", "-p", "--end-of-options", spec)
}

func briefGit(root string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), briefGitTimeout)
	defer cancel()
	argv := []string{
		"-C", root,
		"-c", "protocol.allow=never",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
	}
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.WaitDelay = briefGitWaitDelay
	cmd.Env = gitEnv()
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func briefLimit(i *int, args []string, stderr io.Writer, flag string) (int, int) {
	v, ok := take(i, args)
	if !ok {
		fmt.Fprintf(stderr, "sdf decision brief: %s requires a value\n", flag)
		return 0, 2
	}
	n, err := parseNonNeg(v, true)
	if err != nil {
		fmt.Fprintf(stderr, "sdf decision brief: %s must be a non-negative integer\n", flag)
		return 0, 2
	}
	return n, 0
}

// parseNonNeg reads a non-negative decimal with no sign and no leading zero.
func parseNonNeg(v string, ok bool) (int, error) {
	if !ok || v == "" || len(v) > 9 {
		return 0, strconv.ErrSyntax
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, strconv.ErrSyntax
		}
	}
	if len(v) > 1 && v[0] == '0' {
		return 0, strconv.ErrSyntax
	}
	return strconv.Atoi(v)
}
