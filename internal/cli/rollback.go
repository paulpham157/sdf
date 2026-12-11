package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/ledger"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

const rollbackUsage = "usage: sdf rollback [--json] | --last [--force] | <id> [--force] | --prune <id>... | --prune --before TIME"

type rollbackMode int

const (
	listSets rollbackMode = iota
	rollBackSet
	pruneSets
)

// rollbackRequest is a parsed sdf rollback command line.
type rollbackRequest struct {
	mode  rollbackMode
	json  bool
	last  bool
	force bool
	// ids holds the one set to roll back, or the sets to prune.
	ids []string
	// before is the prune cutoff; zero when pruning by id.
	before time.Time
}

func cmdRollback(args []string, stdout, stderr io.Writer) int {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		fmt.Fprintln(stdout, rollbackUsage)
		fmt.Fprintln(stdout, "")
		fmt.Fprintln(stdout, rollbackHelp)
		return 0
	}
	req, err := parseRollbackArgs(args, time.Now())
	var unknown unknownArgError
	switch {
	case errors.As(err, &unknown):
		unrecognizedArgs(stderr, string(unknown))
		return 2
	case err != nil:
		fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
		return 2
	}
	j, err := backupJournal()
	if err != nil {
		fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
		return 1
	}
	switch req.mode {
	case rollBackSet:
		return rollBack(j, req, recordedCommand(append([]string{"rollback"}, args...)), stdout, stderr)
	case pruneSets:
		return prune(j, req, stdout, stderr)
	default:
		return listBackupSets(j, req.json, stdout, stderr)
	}
}

// unknownArgError is a flag sdf rollback does not take.
type unknownArgError string

func (e unknownArgError) Error() string { return "unknown flag " + string(e) }

func parseRollbackArgs(args []string, now time.Time) (rollbackRequest, error) {
	var req rollbackRequest
	prune, before := false, ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			req.json = true
		case arg == "--last":
			req.last = true
		case arg == "--force":
			req.force = true
		case arg == "--prune":
			prune = true
		case arg == "--before" || strings.HasPrefix(arg, "--before="):
			v, ok := strings.CutPrefix(arg, "--before=")
			if !ok {
				v, ok = take(&i, args)
			}
			if !ok || v == "" {
				return req, errors.New("--before requires a time")
			}
			before = v
		case strings.HasPrefix(arg, "-"):
			return req, unknownArgError(arg)
		default:
			if !slices.Contains(req.ids, arg) {
				req.ids = append(req.ids, arg)
			}
		}
	}
	switch {
	case req.json && (req.last || prune || len(req.ids) > 0):
		return req, errors.New("--json prints the list; it cannot be used with --last, an id, or --prune")
	case prune && (req.last || req.force):
		return req, errors.New("--prune cannot be used with --last or --force")
	case prune && before != "" && len(req.ids) > 0:
		return req, errors.New("--prune takes set ids or --before, not both")
	case prune && before == "" && len(req.ids) == 0:
		return req, errors.New("--prune needs set ids or --before TIME")
	case !prune && before != "":
		return req, errors.New("--before applies only to --prune")
	case req.last && len(req.ids) > 0:
		return req, errors.New("--last cannot be used with a set id")
	case !prune && len(req.ids) > 1:
		return req, errors.New("roll back one set at a time")
	case req.force && !req.last && len(req.ids) == 0:
		return req, errors.New("--force applies to --last or a set id")
	}
	switch {
	case prune && before != "":
		cutoff, err := parseCutoff(before, now)
		if err != nil {
			return req, err
		}
		req.mode, req.before = pruneSets, cutoff
	case prune:
		req.mode = pruneSets
	case req.last || len(req.ids) == 1:
		req.mode = rollBackSet
	}
	return req, nil
}

// parseCutoff reads an RFC3339 time, a Go duration such as 12h, or a number
// of days such as 30d. A duration or a day count is an age before now.
func parseCutoff(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	var age time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 {
			return time.Time{}, fmt.Errorf("--before wants an RFC3339 time, a duration such as 12h, or days such as 30d; got %q", s)
		}
		age = time.Duration(n) * 24 * time.Hour
	} else {
		d, err := time.ParseDuration(s)
		if err != nil || d < 0 {
			return time.Time{}, fmt.Errorf("--before wants an RFC3339 time, a duration such as 12h, or days such as 30d; got %q", s)
		}
		age = d
	}
	return now.Add(-age), nil
}

func listBackupSets(j backup.Journal, asJSON bool, stdout, stderr io.Writer) int {
	sets, err := j.Sets()
	if err != nil {
		fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
		return 1
	}
	if asJSON {
		writeJSON(stdout, struct {
			Sets []backup.Set `json:"sets"`
		}{sets})
		return 0
	}
	if len(sets) == 0 {
		fmt.Fprintf(stdout, "no backup sets in %s\n", displayPath(j.Dir()))
		return 0
	}
	for _, s := range sets {
		line := fmt.Sprintf("%s  %s  %s  %s  %s", s.ID, s.Time.Format(time.RFC3339), s.State, byteSize(s.Bytes), ledger.Safe(s.Command))
		if s.RollbackOf != nil {
			line += fmt.Sprintf("  (rollback of %s)", *s.RollbackOf)
		}
		fmt.Fprintln(stdout, line)
		for _, f := range s.Files {
			fmt.Fprintf(stdout, "  %-9s  %s\n", f.Action, displayPath(f.Path))
		}
	}
	return 0
}

func byteSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	size, unit := float64(n)/1024, "KiB"
	for _, next := range []string{"MiB", "GiB"} {
		if size < 1024 {
			break
		}
		size, unit = size/1024, next
	}
	return fmt.Sprintf("%.1f %s", size, unit)
}

func rollBack(j backup.Journal, req rollbackRequest, command string, stdout, stderr io.Writer) int {
	var id backup.SetID
	if req.last {
		sets, err := j.Sets()
		if err != nil {
			fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
			return 1
		}
		i := slices.IndexFunc(sets, func(s backup.Set) bool {
			return s.State != backup.StateRolledBack && s.RollbackOf == nil
		})
		if i < 0 {
			fmt.Fprintf(stderr, "sdf rollback: no backup set to roll back in %s; --last skips sets already rolled back and rollbacks (to undo a rollback, name its id)\n", displayPath(j.Dir()))
			return 1
		}
		id = sets[i].ID
	} else {
		parsed, err := backup.ParseSetID(req.ids[0])
		if err != nil {
			fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
			return 1
		}
		id = parsed
	}
	res, err := j.Rollback(id, backup.RollbackOptions{Force: req.force, Command: command})
	for _, f := range res.Restored {
		fmt.Fprintf(stdout, "restored %s\n", displayPath(f.Path))
	}
	for _, f := range res.Removed {
		fmt.Fprintf(stdout, "removed %s\n", displayPath(f.Path))
	}
	var drift *backup.DriftError
	switch {
	case errors.As(err, &drift):
		fmt.Fprintf(stderr, "sdf rollback: backup set %s was not rolled back: %d file(s) changed after sdf wrote them; no file was changed\n", drift.Set, len(drift.Files))
		for _, d := range drift.Files {
			copyNote := "sdf created it, so there is no backup copy"
			if d.Backup != "" {
				copyNote = "backup: " + displayPath(d.Backup)
			}
			fmt.Fprintf(stderr, "  %s %s; %s\n", displayPath(d.Path), d.Reason, copyNote)
		}
		fmt.Fprintf(stderr, "to roll back anyway, run sdf rollback %s --force; the current files are kept in the rollback's own backup set\n", drift.Set)
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
		return 1
	}
	if res.Rollback != "" {
		fmt.Fprintf(stdout, "rolled back %s; undo with: sdf rollback %s\n", res.Set, res.Rollback)
	} else {
		fmt.Fprintf(stdout, "rolled back %s; every file was already as it was before\n", res.Set)
	}
	if touchesServeConfig(res) {
		fmt.Fprintln(stdout, "a running sdf daemon keeps its current configuration until you run sdf restart")
	}
	return 0
}

func touchesServeConfig(res backup.RollbackResult) bool {
	home, err := sdfhome.UserHome()
	if err != nil {
		return false
	}
	serve, err := sdfhome.ServeConfigPath(home)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(slices.Concat(res.Restored, res.Removed), func(f backup.File) bool {
		return f.Path == serve || f.Target == serve
	})
}

func prune(j backup.Journal, req rollbackRequest, stdout, stderr io.Writer) int {
	if !req.before.IsZero() {
		pruned, err := j.PruneBefore(req.before)
		for _, id := range pruned {
			fmt.Fprintf(stdout, "pruned %s\n", id)
		}
		if err != nil {
			fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
			return 1
		}
		if len(pruned) == 0 {
			fmt.Fprintf(stdout, "no backup set older than %s\n", req.before.UTC().Format(time.RFC3339))
		}
		return 0
	}
	ids := make([]backup.SetID, 0, len(req.ids))
	for _, s := range req.ids {
		id, err := backup.ParseSetID(s)
		if err != nil {
			fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
			return 1
		}
		ids = append(ids, id)
	}
	if err := j.Prune(ids); err != nil {
		fmt.Fprintf(stderr, "sdf rollback: %s\n", displayErr(err))
		return 1
	}
	for _, id := range ids {
		fmt.Fprintf(stdout, "pruned %s\n", id)
	}
	return 0
}
