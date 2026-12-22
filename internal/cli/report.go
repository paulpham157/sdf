package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/paulpham157/sdf/internal/ledger"
	"github.com/paulpham157/sdf/internal/report"
)

const reportUsage = "usage: sdf report --task ID [--format md|json] [--ledger PATH]"

const reportHelp = `Prints one task from the ledger, the criteria stored in that task record, the evidence for that task, and each verdict's payload hash. It does not read the telemetry store and it does not append. A verdict's cost prints with its basis, computed or agent_reported. A verdict with no cost prints usd and basis as unknown. Acceptance is the object stored on that verdict.

  --task ID         task id (required)
  --format md|json  md is the default
  --ledger PATH     ledger file (default: $SDF_LEDGER, then the data-dir ledger)

A task with no evidence and no verdict prints "no attempt is recorded for this task". An attempt with no verdict prints "attempt ID has no verdict". A key or a value with a control character is quoted. An evidence or verdict row that is not a JSON object is left out and named in the report. Every value names the ledger seq it came from. The report does not compare a stored task_hash, or a hash inside a verdict's evidence list, with the other rows.

Exit 2 is a usage error. Exit 1 is a missing task or a broken chain. Exit 3 is a ledger that cannot be opened or read.`

func cmdReport(args []string, stdout, stderr io.Writer) int {
	const name = "sdf report"
	var taskID, format, path string
	format = "md"
	taskSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		value := func(flag string) (string, bool) {
			if strings.HasPrefix(arg, flag+"=") {
				v := strings.TrimPrefix(arg, flag+"=")
				return v, v != ""
			}
			v, ok := take(&i, args)
			return v, ok && v != ""
		}
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, reportUsage)
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, reportHelp)
			return 0
		case arg == "--task" || strings.HasPrefix(arg, "--task="):
			v, ok := value("--task")
			if !ok {
				fmt.Fprintf(stderr, "%s: --task requires a value\n", name)
				return 2
			}
			taskID, taskSet = v, true
		case arg == "--format" || strings.HasPrefix(arg, "--format="):
			v, ok := value("--format")
			if !ok {
				fmt.Fprintf(stderr, "%s: --format requires a value\n", name)
				return 2
			}
			format = v
		case arg == "--ledger" || strings.HasPrefix(arg, "--ledger="):
			v, ok := value("--ledger")
			if !ok {
				fmt.Fprintf(stderr, "%s: --ledger requires a value\n", name)
				return 2
			}
			path = v
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if !taskSet {
		fmt.Fprintf(stderr, "%s: --task is required\n", name)
		return 2
	}
	if format != "md" && format != "json" {
		fmt.Fprintf(stderr, "%s: --format must be md or json\n", name)
		return 2
	}
	if err := ledger.ValidID(taskID); err != nil {
		fmt.Fprintf(stderr, "%s: --task: %s\n", name, ledger.Safe(err.Error()))
		return 2
	}
	if path == "" {
		p, err := ledger.DefaultPath()
		if err != nil {
			fmt.Fprintf(stderr, "%s: %s\n", name, ledger.Safe(err.Error()))
			return exitIO
		}
		path = p
	}
	l, verified, code := openVerified(name, path, stderr)
	if code != 0 {
		return code
	}
	defer l.Close()
	if !verified.OK {
		fmt.Fprintf(stderr, "%s: ledger broken: %s\n", name, describeFailure(verified.Failure))
		return 1
	}
	rep, err := report.Build(context.Background(), l, taskID)
	if errors.Is(err, report.ErrTaskNotFound) {
		fmt.Fprintf(stderr, "%s: task %q is not in the ledger\n", name, taskID)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", name, ledger.Safe(err.Error()))
		return 1
	}
	if err := report.Write(stdout, rep, format); err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", name, ledger.Safe(err.Error()))
		return 1
	}
	return 0
}
