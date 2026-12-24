package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/outcome"
	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/summary"
)

const compareUsage = "usage: sdf compare [--db PATH] [--json] [--prices bundled|PATH] [--repo PATH] [--github]"

type compareDoc struct {
	Schema     string           `json:"schema"`
	Variants   []compareVariant `json:"variants"`
	Tasks      []compareTask    `json:"tasks"`
	ParentRuns []compareParent  `json:"parent_runs"`
}

type compareVariant struct {
	Variant      string         `json:"variant"`
	Sessions     int            `json:"sessions"`
	CostUSD      string         `json:"cost_usd"`
	MergeOutcome string         `json:"merge_outcome"`
	Wilson95     *compareWilson `json:"wilson95"`
}

type compareTask struct {
	Task     string         `json:"task"`
	Variant  string         `json:"variant"`
	Count    int            `json:"count"`
	Wilson95 *compareWilson `json:"wilson95"`
}

type compareParent struct {
	ParentRun string `json:"parent_run"`
	Sessions  int    `json:"sessions"`
	CostUSD   string `json:"cost_usd"`
}

type compareWilson struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

func cmdCompare(args []string, stdout, stderr io.Writer) int {
	dbPath := implicitStorePath()
	asJSON := false
	pricesSpec := ""
	repoPath := ""
	github := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, compareUsage)
			fmt.Fprintln(stdout, "")
			fmt.Fprintln(stdout, compareHelp)
			return 0
		case arg == "--db" || strings.HasPrefix(arg, "--db="):
			v, ok := cliFlagValue(&i, args, arg, "--db")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf compare: --db requires a value")
				return 2
			}
			dbPath = v
		case arg == "--json":
			asJSON = true
		case arg == "--prices" || strings.HasPrefix(arg, "--prices="):
			v, ok := cliFlagValue(&i, args, arg, "--prices")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf compare: --prices requires bundled or a path")
				return 2
			}
			pricesSpec = v
		case arg == "--repo" || strings.HasPrefix(arg, "--repo="):
			v, ok := cliFlagValue(&i, args, arg, "--repo")
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf compare: --repo requires a path")
				return 2
			}
			repoPath = v
		case arg == "--github":
			github = true
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	prices, err := pricing.ResolveCatalog(pricesSpec)
	if err != nil {
		fmt.Fprintf(stderr, "sdf compare: %s\n", displayErr(err))
		return 1
	}
	db, err := openReadOnly(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf compare: %s\n", displayErr(err))
		return 1
	}
	labels, err := db.LoadSessionLabels()
	if err != nil {
		_ = db.Close()
		fmt.Fprintf(stderr, "sdf compare: %s\n", displayErr(err))
		return 1
	}
	records, err := db.Load()
	_ = db.Close()
	if err != nil {
		fmt.Fprintf(stderr, "sdf compare: %s\n", displayErr(err))
		return 1
	}
	report := summary.SummarizeWith(records, false, prices)
	gitOpt := outcome.Options{Repo: repoPath}
	if github {
		lookup, err := outcome.NewGitHub()
		if err != nil {
			gitOpt.GitHubNote = err.Error()
			fmt.Fprintf(stderr, "sdf compare: %s\n", displayErr(err))
		} else {
			gitOpt.Lookup = lookup
		}
	}
	if github || repoPath != "" {
		outcome.Attach(&report, gitOpt)
	}
	doc := buildCompare(labels, report, github)
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			fmt.Fprintf(stderr, "sdf compare: %s\n", displayErr(err))
			return 1
		}
		return 0
	}
	fmt.Fprint(stdout, formatCompare(doc))
	return 0
}

func buildCompare(labels []store.SessionLabel, report summary.Report, github bool) compareDoc {
	costBySession := map[string]string{}
	outcomeBySession := map[string]*summary.SessionOutcome{}
	for _, session := range report.Sessions {
		if usd, ok := summary.KnownComputedUSD(session.ComputedCost); ok {
			costBySession[session.SessionID] = usd
		}
		outcomeBySession[session.SessionID] = session.Outcome
	}

	type variantAcc struct {
		sessions int
		pass     int
		cost     *big.Rat
		unknown  bool
		outcomes []string
	}
	type taskKey struct{ task, variant string }
	type taskAcc struct {
		count int
		pass  int
	}
	type parentAcc struct {
		sessions int
		cost     *big.Rat
		unknown  bool
	}

	variants := map[string]*variantAcc{}
	tasks := map[taskKey]*taskAcc{}
	parents := map[string]*parentAcc{}

	for _, label := range labels {
		cost := costBySession[label.SessionID]
		if label.Variant != "" {
			acc := variants[label.Variant]
			if acc == nil {
				acc = &variantAcc{cost: new(big.Rat)}
				variants[label.Variant] = acc
			}
			acc.sessions++
			if label.Gate == "pass" {
				acc.pass++
			}
			if cost == "" {
				acc.unknown = true
			} else if rat, ok := new(big.Rat).SetString(cost); ok {
				acc.cost.Add(acc.cost, rat)
			} else {
				acc.unknown = true
			}
			acc.outcomes = append(acc.outcomes, mergeOutcomeOf(outcomeBySession[label.SessionID], github))
		}
		if label.Task != "" && label.Variant != "" {
			key := taskKey{label.Task, label.Variant}
			acc := tasks[key]
			if acc == nil {
				acc = &taskAcc{}
				tasks[key] = acc
			}
			acc.count++
			if label.Gate == "pass" {
				acc.pass++
			}
		}
		if label.ParentRun != "" {
			acc := parents[label.ParentRun]
			if acc == nil {
				acc = &parentAcc{cost: new(big.Rat)}
				parents[label.ParentRun] = acc
			}
			acc.sessions++
			if cost == "" {
				acc.unknown = true
			} else if rat, ok := new(big.Rat).SetString(cost); ok {
				acc.cost.Add(acc.cost, rat)
			} else {
				acc.unknown = true
			}
		}
	}

	doc := compareDoc{
		Schema:     "sdf.compare/v1",
		Variants:   []compareVariant{},
		Tasks:      []compareTask{},
		ParentRuns: []compareParent{},
	}
	variantNames := make([]string, 0, len(variants))
	for name := range variants {
		variantNames = append(variantNames, name)
	}
	sort.Strings(variantNames)
	for _, name := range variantNames {
		acc := variants[name]
		row := compareVariant{
			Variant:      name,
			Sessions:     acc.sessions,
			CostUSD:      costText(acc.cost, acc.unknown),
			MergeOutcome: combineMerge(acc.outcomes, github),
			Wilson95:     wilsonOf(acc.pass, acc.sessions),
		}
		doc.Variants = append(doc.Variants, row)
	}

	taskKeys := make([]taskKey, 0, len(tasks))
	for key := range tasks {
		taskKeys = append(taskKeys, key)
	}
	sort.Slice(taskKeys, func(i, j int) bool {
		if taskKeys[i].task != taskKeys[j].task {
			return taskKeys[i].task < taskKeys[j].task
		}
		return taskKeys[i].variant < taskKeys[j].variant
	})
	for _, key := range taskKeys {
		acc := tasks[key]
		doc.Tasks = append(doc.Tasks, compareTask{
			Task:     key.task,
			Variant:  key.variant,
			Count:    acc.count,
			Wilson95: wilsonOf(acc.pass, acc.count),
		})
	}

	parentNames := make([]string, 0, len(parents))
	for name := range parents {
		parentNames = append(parentNames, name)
	}
	sort.Strings(parentNames)
	for _, name := range parentNames {
		acc := parents[name]
		doc.ParentRuns = append(doc.ParentRuns, compareParent{
			ParentRun: name,
			Sessions:  acc.sessions,
			CostUSD:   costText(acc.cost, acc.unknown),
		})
	}
	return doc
}

func mergeOutcomeOf(out *summary.SessionOutcome, github bool) string {
	if !github {
		return "unknown"
	}
	if out == nil || out.Accepted == nil {
		return "unknown"
	}
	if *out.Accepted {
		return "merged"
	}
	return "unmerged"
}

func combineMerge(outcomes []string, github bool) string {
	if !github || len(outcomes) == 0 {
		return "unknown"
	}
	first := outcomes[0]
	for _, item := range outcomes[1:] {
		if item != first {
			return "mixed"
		}
	}
	return first
}

func wilsonOf(k, n int) *compareWilson {
	iv, ok := decision.Wilson95(k, n)
	if !ok {
		return nil
	}
	return &compareWilson{Low: iv.Low, High: iv.High}
}

func wilsonText(w *compareWilson) string {
	if w == nil {
		return "wilson95_low=unknown wilson95_high=unknown"
	}
	return "wilson95_low=" + strconv.FormatFloat(w.Low, 'f', 6, 64) +
		" wilson95_high=" + strconv.FormatFloat(w.High, 'f', 6, 64)
}

func costText(sum *big.Rat, unknown bool) string {
	if unknown || sum == nil {
		return "unknown"
	}
	if sum.Sign() == 0 {
		return "0"
	}
	text := strings.TrimRight(strings.TrimRight(sum.FloatString(24), "0"), ".")
	if text == "" || text == "-" {
		return "0"
	}
	return text
}

func formatCompare(doc compareDoc) string {
	var b strings.Builder
	b.WriteString("variants\n")
	for _, row := range doc.Variants {
		fmt.Fprintf(&b, "%s sessions=%d cost_usd=%s merge_outcome=%s\n", row.Variant, row.Sessions, row.CostUSD, row.MergeOutcome)
	}
	b.WriteString("tasks\n")
	for _, row := range doc.Tasks {
		fmt.Fprintf(&b, "%s %s count=%d %s\n", row.Task, row.Variant, row.Count, wilsonText(row.Wilson95))
	}
	b.WriteString("parent_runs\n")
	for _, row := range doc.ParentRuns {
		fmt.Fprintf(&b, "%s sessions=%d cost_usd=%s\n", row.ParentRun, row.Sessions, row.CostUSD)
	}
	return b.String()
}
