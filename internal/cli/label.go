package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulpham157/sdf/internal/store"
)

const (
	labelUsage = "usage: sdf label --session ID [--variant TEXT] [--harness TEXT] [--parent-run ID] [--phase TEXT] [--trial N] [--task ID] [--stop-reason TEXT] [--gate TEXT] [--db PATH]"
	labelCap   = 64
)

func cmdLabel(args []string, stdout, stderr io.Writer) int {
	dbPath := implicitStorePath()
	var (
		session, variant, harness, parent, phase, task, stop, gate string
		trial                                                      *int
		sessionSet                                                 bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, labelUsage)
			fmt.Fprintln(stdout, "")
			fmt.Fprintln(stdout, labelHelp)
			return 0
		case arg == "--db" || strings.HasPrefix(arg, "--db="):
			v, ok := cliFlagValue(&i, args, arg, "--db")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf label: --db requires a value")
				return 2
			}
			dbPath = v
		case arg == "--session" || strings.HasPrefix(arg, "--session="):
			v, ok := cliFlagValue(&i, args, arg, "--session")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf label: --session requires a value")
				return 2
			}
			session, sessionSet = v, true
		case arg == "--variant" || strings.HasPrefix(arg, "--variant="):
			v, ok := cliFlagValue(&i, args, arg, "--variant")
			if !ok {
				fmt.Fprintln(stderr, "sdf label: --variant requires a value")
				return 2
			}
			variant = v
		case arg == "--harness" || strings.HasPrefix(arg, "--harness="):
			v, ok := cliFlagValue(&i, args, arg, "--harness")
			if !ok {
				fmt.Fprintln(stderr, "sdf label: --harness requires a value")
				return 2
			}
			harness = v
		case arg == "--parent-run" || strings.HasPrefix(arg, "--parent-run="):
			v, ok := cliFlagValue(&i, args, arg, "--parent-run")
			if !ok {
				fmt.Fprintln(stderr, "sdf label: --parent-run requires a value")
				return 2
			}
			parent = v
		case arg == "--phase" || strings.HasPrefix(arg, "--phase="):
			v, ok := cliFlagValue(&i, args, arg, "--phase")
			if !ok {
				fmt.Fprintln(stderr, "sdf label: --phase requires a value")
				return 2
			}
			phase = v
		case arg == "--trial" || strings.HasPrefix(arg, "--trial="):
			v, ok := cliFlagValue(&i, args, arg, "--trial")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf label: --trial requires a value")
				return 2
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				fmt.Fprintln(stderr, "sdf label: --trial must be an integer")
				return 2
			}
			trial = &n
		case arg == "--task" || strings.HasPrefix(arg, "--task="):
			v, ok := cliFlagValue(&i, args, arg, "--task")
			if !ok {
				fmt.Fprintln(stderr, "sdf label: --task requires a value")
				return 2
			}
			task = v
		case arg == "--stop-reason" || strings.HasPrefix(arg, "--stop-reason="):
			v, ok := cliFlagValue(&i, args, arg, "--stop-reason")
			if !ok {
				fmt.Fprintln(stderr, "sdf label: --stop-reason requires a value")
				return 2
			}
			stop = v
		case arg == "--gate" || strings.HasPrefix(arg, "--gate="):
			v, ok := cliFlagValue(&i, args, arg, "--gate")
			if !ok {
				fmt.Fprintln(stderr, "sdf label: --gate requires a value")
				return 2
			}
			gate = v
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if !sessionSet {
		fmt.Fprintln(stderr, labelUsage)
		return 2
	}
	for _, item := range []struct {
		key, value string
	}{
		{"session", session},
		{"variant", variant},
		{"harness", harness},
		{"parent-run", parent},
		{"phase", phase},
		{"task", task},
		{"stop-reason", stop},
		{"gate", gate},
	} {
		if utf8.RuneCountInString(item.value) > labelCap {
			fmt.Fprintf(stderr, "sdf label: %s is longer than %d characters\n", item.key, labelCap)
			return 1
		}
	}
	db, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf label: %s\n", displayErr(err))
		return 1
	}
	defer db.Close()
	ok, err := db.KnownSession(session)
	if err != nil {
		fmt.Fprintf(stderr, "sdf label: %s\n", displayErr(err))
		return 1
	}
	if !ok {
		fmt.Fprintf(stderr, "sdf label: unknown reference: session %s\n", session)
		return 1
	}
	if err := db.PutSessionLabel(store.SessionLabel{
		SessionID:  session,
		Variant:    variant,
		Harness:    harness,
		ParentRun:  parent,
		Phase:      phase,
		Trial:      trial,
		Task:       task,
		StopReason: stop,
		Gate:       gate,
	}); err != nil {
		fmt.Fprintf(stderr, "sdf label: %s\n", displayErr(err))
		return 1
	}
	return 0
}

func cliFlagValue(i *int, args []string, arg, name string) (string, bool) {
	if strings.HasPrefix(arg, name+"=") {
		return strings.TrimPrefix(arg, name+"="), true
	}
	return take(i, args)
}
