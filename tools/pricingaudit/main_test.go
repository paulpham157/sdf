package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAudit(t *testing.T) {
	tests := []struct {
		name      string
		bundle    string
		ref       string
		threshold float64
		check     func(t *testing.T, rep report)
	}{
		{
			name:      "ratio both directions",
			threshold: 2,
			bundle: `{
				"models": [
					{"id": "z/under", "pricing": {"prompt": "0.000001", "completion": "0.000004"}},
					{"id": "a/over", "pricing": {"prompt": "0.000001", "completion": "0.000010"}}
				]
			}`,
			ref: `{
				"entries": [
					{"ids": ["z/under"], "input": 8, "output": 2, "source_url": "https://example.test/under", "retrieved": "2026-12-01"},
					{"ids": ["a/over"], "input": 4, "output": 2, "source_url": "https://example.test/over", "retrieved": "2026-12-02"}
				]
			}`,
			check: func(t *testing.T, rep report) {
				if len(rep.mismatches) != 2 {
					t.Fatalf("mismatches: %+v", rep.mismatches)
				}
				under := rep.mismatches[0]
				if under.id != "z/under" || under.direction != "under" || under.ratio != 8 {
					t.Fatalf("under row: %+v", under)
				}
				if !under.fields[0].under || under.fields[0].name != "input" || under.fields[0].ratio != 8 {
					t.Fatalf("under input field: %+v", under.fields)
				}
				if under.fields[1].name != "output" || under.fields[1].under || under.fields[1].ratio != 2 {
					t.Fatalf("under output field: %+v", under.fields[1])
				}
				over := rep.mismatches[1]
				if over.id != "a/over" || over.direction != "over" || over.ratio != 5 {
					t.Fatalf("over row: %+v", over)
				}
				if over.fields[0].name != "input" || !over.fields[0].under || over.fields[0].ratio != 4 {
					t.Fatalf("over input field: %+v", over.fields[0])
				}
				if over.fields[1].name != "output" || over.fields[1].under || over.fields[1].ratio != 5 {
					t.Fatalf("over output field: %+v", over.fields[1])
				}
				if over.sourceURL != "https://example.test/over" || over.retrieved != "2026-12-02" {
					t.Fatalf("source: %+v", over)
				}
			},
		},
		{
			name:      "threshold strict",
			threshold: 2,
			bundle: `{
				"models": [
					{"id": "m/exact", "pricing": {"prompt": "0.000002", "completion": "0.000002"}},
					{"id": "m/above", "pricing": {"prompt": "0.0000025", "completion": "0.0000025"}},
					{"id": "m/under", "pricing": {"prompt": "0.000001", "completion": "0.000001"}}
				]
			}`,
			ref: `{
				"entries": [
					{"ids": ["m/exact"], "input": 1, "output": 1, "source_url": "https://example.test/e", "retrieved": "2026-12-07"},
					{"ids": ["m/above"], "input": 1, "output": 1, "source_url": "https://example.test/a", "retrieved": "2026-12-07"},
					{"ids": ["m/under"], "input": 4, "output": 4, "source_url": "https://example.test/u", "retrieved": "2026-12-07"}
				]
			}`,
			check: func(t *testing.T, rep report) {
				exact, ok := findRow(rep.matched, "m/exact")
				if !ok || exact.exceeds || exact.inf || exact.ratio != 2 {
					t.Fatalf("exact 2x should not be flagged: %+v ok=%v", exact, ok)
				}
				if _, ok := findRow(rep.mismatches, "m/exact"); ok {
					t.Fatal("exact 2x listed as a mismatch")
				}
				above, ok := findRow(rep.mismatches, "m/above")
				if !ok || !above.exceeds || above.direction != "over" || above.ratio != 2.5 {
					t.Fatalf("above: %+v", above)
				}
				under, ok := findRow(rep.mismatches, "m/under")
				if !ok || under.direction != "under" || under.ratio != 4 {
					t.Fatalf("under: %+v", under)
				}
				if rep.mismatches[0].id != "m/under" || rep.mismatches[1].id != "m/above" {
					t.Fatalf("sort: %s then %s", rep.mismatches[0].id, rep.mismatches[1].id)
				}
			},
		},
		{
			name:      "exact 2x float noise",
			threshold: 2,
			bundle: `{
				"models": [
					{"id": "g/tenth", "pricing": {"prompt": "0.0000001", "input_cache_read": "0.0000001"}},
					{"id": "n/four", "pricing": {"prompt": "0.0000004"}},
					{"id": "n/eight", "pricing": {"prompt": "0.0000008"}}
				]
			}`,
			ref: `{
				"entries": [
					{"ids": ["g/tenth"], "input": 0.2, "cache_read": 0.2, "source_url": "https://example.test/g", "retrieved": "2026-12-07"},
					{"ids": ["n/four"], "input": 0.8, "source_url": "https://example.test/f", "retrieved": "2026-12-07"},
					{"ids": ["n/eight"], "input": 0.4, "source_url": "https://example.test/e", "retrieved": "2026-12-07"}
				]
			}`,
			check: func(t *testing.T, rep report) {
				if len(rep.mismatches) != 0 {
					t.Fatalf("exact 2x flagged: %+v", rep.mismatches)
				}
				tenth, ok := findRow(rep.matched, "g/tenth")
				if !ok || tenth.exceeds || tenth.inf || tenth.ratio != 2 || tenth.direction != "under" {
					t.Fatalf("0.0000001 vs 0.2: %+v", tenth)
				}
				in := fieldByName(t, tenth, "input")
				cache := fieldByName(t, tenth, "cache_read")
				if in.ratio != 2 || !in.under || cache.ratio != 2 || !cache.under {
					t.Fatalf("tenth fields: %+v", tenth.fields)
				}
				four, ok := findRow(rep.matched, "n/four")
				if !ok || four.exceeds || four.inf || four.ratio != 2 || four.direction != "under" {
					t.Fatalf("0.0000004 vs 0.8: %+v", four)
				}
				eight, ok := findRow(rep.matched, "n/eight")
				if !ok || eight.exceeds || eight.inf || eight.ratio != 2 || eight.direction != "over" {
					t.Fatalf("0.0000008 vs 0.4: %+v", eight)
				}
			},
		},
		{
			name:      "inf mismatch",
			threshold: 2,
			bundle: `{
				"models": [
					{"id": "a/off-zero", "pricing": {"prompt": "0.000005", "completion": "0.000001"}},
					{"id": "m/both-zero", "pricing": {"prompt": "0", "completion": "0.000002"}},
					{"id": "z/bundle-zero", "pricing": {"prompt": "0", "completion": "0.000001"}}
				]
			}`,
			ref: `{
				"entries": [
					{"ids": ["a/off-zero"], "input": 0, "output": 1, "source_url": "https://example.test/a", "retrieved": "2026-12-07"},
					{"ids": ["m/both-zero"], "input": 0, "output": 2, "source_url": "https://example.test/m", "retrieved": "2026-12-07"},
					{"ids": ["z/bundle-zero"], "input": 5, "output": 1, "source_url": "https://example.test/z", "retrieved": "2026-12-07"}
				]
			}`,
			check: func(t *testing.T, rep report) {
				if len(rep.mismatches) != 2 {
					t.Fatalf("mismatches: %+v", idsOf(rep.mismatches))
				}
				if rep.mismatches[0].id != "a/off-zero" || !rep.mismatches[0].inf || rep.mismatches[0].direction != "over" {
					t.Fatalf("official zero: %+v", rep.mismatches[0])
				}
				if rep.mismatches[1].id != "z/bundle-zero" || !rep.mismatches[1].inf || rep.mismatches[1].direction != "under" {
					t.Fatalf("bundle zero: %+v", rep.mismatches[1])
				}
				both, ok := findRow(rep.matched, "m/both-zero")
				if !ok || both.exceeds || both.inf || both.ratio != 1 {
					t.Fatalf("both zero: %+v", both)
				}
				in := fieldByName(t, both, "input")
				if in.inf || in.ratio != 1 || in.bundled != 0 || in.official != 0 {
					t.Fatalf("both-zero input: %+v", in)
				}
			},
		},
		{
			name:      "variant nearest",
			threshold: 2,
			bundle: `{
				"models": [
					{"id": "ds/peakish", "pricing": {"prompt": "0.000003", "completion": "0.000003"}},
					{"id": "ds/offover", "pricing": {"prompt": "0.0000005", "completion": "0.0000005"}},
					{"id": "ds/basewin", "pricing": {"prompt": "0.000010", "completion": "0.000010"}},
					{"id": "ds/tie", "pricing": {"prompt": "0.000004", "completion": "0.000004"}},
					{"id": "g/flash", "pricing": {"prompt": "0.000002", "completion": "0.000002"}}
				]
			}`,
			ref: `{
				"entries": [
					{
						"ids": ["ds/peakish", "ds/offover", "ds/basewin"],
						"input": 10, "output": 10,
						"source_url": "https://example.test/ds", "retrieved": "2026-12-07",
						"variants": [
							{"label": "off-peak", "kind": "peak_offpeak", "input": 2, "output": 2},
							{"label": "peak", "kind": "peak_offpeak", "input": 4, "output": 4}
						]
					},
					{
						"ids": ["ds/tie"],
						"input": 4, "output": 4,
						"source_url": "https://example.test/tie", "retrieved": "2026-12-07",
						"variants": [
							{"label": "peak", "kind": "peak_offpeak", "input": 4, "output": 4}
						]
					},
					{
						"ids": ["g/flash"],
						"input": 1, "output": 1,
						"source_url": "https://example.test/g", "retrieved": "2026-12-07",
						"variants": [
							{"label": "through 2026-12-31", "kind": "scheduled_change", "input": 1, "output": 1},
							{"label": "from 2027-01-01", "kind": "scheduled_change", "input": 2, "output": 2}
						]
					}
				]
			}`,
			check: func(t *testing.T, rep report) {
				peak, ok := findRow(rep.matched, "ds/peakish")
				if !ok || peak.nearest != "peak" || peak.exceeds || peak.kind != "peak_offpeak" {
					t.Fatalf("peakish: %+v", peak)
				}
				if math.Abs(peak.ratio-4.0/3.0) > 1e-9 {
					t.Fatalf("peakish ratio %v", peak.ratio)
				}
				off, ok := findRow(rep.matched, "ds/offover")
				if !ok || off.nearest != "off-peak" || !off.exceeds || off.direction != "under" || off.ratio != 4 {
					t.Fatalf("offover: %+v", off)
				}
				base, ok := findRow(rep.matched, "ds/basewin")
				if !ok || base.nearest != "base" || base.exceeds || base.ratio != 1 {
					t.Fatalf("basewin: %+v", base)
				}
				tie, ok := findRow(rep.matched, "ds/tie")
				if !ok || tie.nearest != "base" || tie.ratio != 1 {
					t.Fatalf("tie should keep base: %+v", tie)
				}
				flash, ok := findRow(rep.matched, "g/flash")
				if !ok || flash.nearest != "from 2027-01-01" || flash.kind != "scheduled_change" || flash.exceeds {
					t.Fatalf("flash: %+v", flash)
				}
				if len(rep.mismatches) != 1 || rep.mismatches[0].id != "ds/offover" {
					t.Fatalf("mismatches: %+v", idsOf(rep.mismatches))
				}
				if len(rep.timeVarying) != 2 {
					t.Fatalf("groups: %+v", rep.timeVarying)
				}
				if rep.timeVarying[0].kind != "peak_offpeak" || rep.timeVarying[1].kind != "scheduled_change" {
					t.Fatalf("kind order: %s %s", rep.timeVarying[0].kind, rep.timeVarying[1].kind)
				}
				got := idsOf(rep.timeVarying[0].rows)
				want := []string{"ds/basewin", "ds/offover", "ds/peakish", "ds/tie"}
				if strings.Join(got, ",") != strings.Join(want, ",") {
					t.Fatalf("peak ids: %v", got)
				}
				if rep.kindCounts[0].count != 4 || rep.kindCounts[1].count != 1 {
					t.Fatalf("kind counts: %+v", rep.kindCounts)
				}
			},
		},
		{
			name:      "no-source prefix",
			threshold: 2,
			bundle: `{
				"models": [
					{"id": "qwen/a", "pricing": {"prompt": "0.000001"}},
					{"id": "qwen/qwq-1", "pricing": {"prompt": "0.000001"}},
					{"id": "qwen/qwq", "pricing": {"prompt": "0.000001"}},
					{"id": "other/z", "pricing": {"prompt": "0.000001"}},
					{"id": "other/a", "pricing": {"prompt": "0.000001"}},
					{"id": "~latest", "pricing": {"prompt": "0.000001"}},
					{"id": "bare", "pricing": {"prompt": "0.000001"}}
				]
			}`,
			ref: `{
				"entries": [
					{"ids": ["missing/id"], "input": 1, "output": 1, "source_url": "https://example.test/m", "retrieved": "2026-12-07"}
				],
				"no_source_reasons": {
					"qwen/": "qwen page",
					"qwen/qwq": "qwq page",
					"~": "alias"
				},
				"default_no_source_reason": "default reason"
			}`,
			check: func(t *testing.T, rep report) {
				if rep.withOfficial != 0 || rep.noSourceTotal() != 7 {
					t.Fatalf("counts official=%d nosource=%d", rep.withOfficial, rep.noSourceTotal())
				}
				if len(rep.absent) != 1 || rep.absent[0] != "missing/id" {
					t.Fatalf("absent: %v", rep.absent)
				}
				want := []struct{ prefix, reason, ids string }{
					{"bare", "default reason", "bare"},
					{"other/", "default reason", "other/a,other/z"},
					{"qwen/", "qwen page", "qwen/a"},
					{"qwen/qwq", "qwq page", "qwen/qwq,qwen/qwq-1"},
					{"~", "alias", "~latest"},
				}
				if len(rep.noSource) != len(want) {
					t.Fatalf("groups: %+v", rep.noSource)
				}
				for i, w := range want {
					g := rep.noSource[i]
					if g.prefix != w.prefix || g.reason != w.reason || strings.Join(g.ids, ",") != w.ids {
						t.Fatalf("group %d: %+v", i, g)
					}
				}
			},
		},
		{
			name:      "missing field skipped",
			threshold: 2,
			bundle: `{
				"models": [
					{"id": "a/no-cache-in-ref", "pricing": {"prompt": "0.000001", "completion": "0.000001", "input_cache_read": "0.0001", "overrides": [{}]}},
					{"id": "b/no-cache-in-bundle", "pricing": {"prompt": "0.000001", "completion": "0.000002"}}
				]
			}`,
			ref: `{
				"entries": [
					{"ids": ["a/no-cache-in-ref"], "input": 1, "output": 1, "source_url": "https://example.test/a", "retrieved": "2026-12-07"},
					{"ids": ["b/no-cache-in-bundle"], "input": 1, "output": 2, "cache_read": 99, "source_url": "https://example.test/b", "retrieved": "2026-12-07"}
				]
			}`,
			check: func(t *testing.T, rep report) {
				if rep.overrides != 1 {
					t.Fatalf("overrides %d", rep.overrides)
				}
				if len(rep.mismatches) != 0 {
					t.Fatalf("skipped fields should not flag: %+v", rep.mismatches)
				}
				a, ok := findRow(rep.matched, "a/no-cache-in-ref")
				if !ok || len(a.fields) != 2 || a.exceeds {
					t.Fatalf("a: %+v", a)
				}
				if a.fields[0].name != "input" || a.fields[1].name != "output" {
					t.Fatalf("a fields: %+v", a.fields)
				}
				b, ok := findRow(rep.matched, "b/no-cache-in-bundle")
				if !ok || len(b.fields) != 2 || b.exceeds {
					t.Fatalf("b: %+v", b)
				}
				out := fieldByName(t, b, "output")
				if out.bundled != 2 || out.official != 2 || out.ratio != 1 {
					t.Fatalf("b output: %+v", out)
				}
				if fieldNames(b) != "input,output" {
					t.Fatalf("b field names: %s", fieldNames(b))
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := mustAudit(t, tt.bundle, tt.ref, tt.threshold)
			tt.check(t, rep)
		})
	}
}

func TestRealBundleReferenceIDsExist(t *testing.T) {
	const (
		bundlePath = "../../internal/pricing/openrouter.json"
		refPath    = "official.json"
	)
	rep, err := loadAndAudit(bundlePath, refPath, 2)
	if err != nil {
		t.Fatal(err)
	}
	if rep.bundled == 0 || rep.withOfficial+rep.noSourceTotal()+len(rep.unpricedPresent) != rep.bundled {
		t.Fatalf("bundle=%d official=%d nosource=%d unpriced=%d", rep.bundled, rep.withOfficial, rep.noSourceTotal(), len(rep.unpricedPresent))
	}
	under, over := rep.underOver()
	if under+over != len(rep.mismatches) {
		t.Fatalf("direction split %d+%d != %d", under, over, len(rep.mismatches))
	}

	// Both catalogs must parse. A reference id the bundle does not ship is
	// a warning, not a parse error. The report must list exactly that set.
	bundleIDs := idSet(t, bundlePath, true)
	refIDs := idSet(t, refPath, false)
	if len(refIDs) == 0 {
		t.Fatal("official.json has no ids")
	}
	unpriced := unpricedRefIDs(t, refPath)
	var missing []string
	for id := range refIDs {
		if _, ok := bundleIDs[id]; ok {
			continue
		}
		if _, ok := unpriced[id]; ok {
			continue
		}
		missing = append(missing, id)
	}
	sort.Strings(missing)
	if strings.Join(missing, "\n") != strings.Join(rep.absent, "\n") {
		t.Fatalf("absent report %v, independent diff %v", rep.absent, missing)
	}
	for _, id := range rep.absent {
		if _, ok := bundleIDs[id]; ok {
			t.Fatalf("reference id %s is in the bundle", id)
		}
		if _, ok := unpriced[id]; ok {
			t.Fatalf("unpriced id %s was reported absent", id)
		}
	}
	for id := range unpriced {
		if _, ok := bundleIDs[id]; ok {
			t.Fatalf("unpriced id %s is priced in the bundle", id)
		}
		for _, absent := range rep.absent {
			if absent == id {
				t.Fatalf("unpriced id %s was reported absent", id)
			}
		}
	}
}

func TestFormatsAndWarning(t *testing.T) {
	bundle := `{
		"models": [
			{"id": "acme/zero", "pricing": {"prompt": "0", "completion": "0.000001", "overrides": [{"min_prompt_tokens": 1}]}},
			{"id": "ds/m", "pricing": {"prompt": "0.000002", "completion": "0.000002"}},
			{"id": "qwen/a", "pricing": {"prompt": "0.000001"}}
		]
	}`
	ref := `{
		"entries": [
			{"ids": ["acme/zero"], "input": 1, "output": 1, "source_url": "https://example.test/a", "retrieved": "2026-12-07"},
			{
				"ids": ["ds/m"], "input": 8, "output": 8,
				"source_url": "https://example.test/ds", "retrieved": "2026-12-07",
				"variants": [
					{"label": "off-peak", "kind": "peak_offpeak", "input": 2, "output": 2},
					{"label": "peak", "kind": "peak_offpeak", "input": 4, "output": 4}
				]
			},
			{"ids": ["missing/id"], "input": 1, "output": 1, "source_url": "https://example.test/m", "retrieved": "2026-12-07"}
		],
		"no_source_reasons": {"qwen/": "qwen page"},
		"default_no_source_reason": "default reason"
	}`
	dir := writeFixture(t, bundle, ref)
	args := []string{
		"-bundle", filepath.Join(dir, "bundle.json"),
		"-ref", filepath.Join(dir, "ref.json"),
		"-threshold", "2",
	}

	var stdout, stderr bytes.Buffer
	if code := run(append(args, "-format", "text"), &stdout, &stderr); code != 1 {
		t.Fatalf("text exit %d\n%s", code, stderr.String())
	}
	text := stdout.String()
	if !strings.Contains(stderr.String(), "warning: reference id not in bundle: missing/id") {
		t.Fatalf("stderr: %s", stderr.String())
	}
	if !strings.Contains(text, "missing/id") {
		t.Fatal("text output omitted the absent reference id")
	}
	if !strings.Contains(text, "rows with conditional overrides; base rate compared: 1") {
		t.Fatalf("overrides line missing:\n%s", text)
	}
	if !strings.Contains(text, "ratio: inf") || !strings.Contains(text, "direction: under") {
		t.Fatalf("inf row missing:\n%s", text)
	}
	order := []string{
		"\nsummary\n",
		"\nrows differing by more than 2x\n",
		"\ntime-varying official price\n",
		"\nno official source\n",
	}
	prev := -1
	for _, heading := range order {
		at := strings.Index(text, heading)
		if at < 0 || at <= prev {
			t.Fatalf("heading %q at %d (prev %d)\n%s", heading, at, prev, text)
		}
		prev = at
	}
	if !strings.Contains(text, "nearest: off-peak") || !strings.Contains(text, "exceeds_threshold: false") {
		t.Fatalf("time-varying block:\n%s", text)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run(append(args, "-format", "markdown"), &stdout, &stderr); code != 1 {
		t.Fatalf("markdown exit %d", code)
	}
	md := stdout.String()
	mdOrder := []string{
		"## Summary",
		"## Rows differing by more than 2x",
		"## Time-varying official price",
		"### peak/off-peak",
		"## No official source",
	}
	prev = -1
	for _, heading := range mdOrder {
		at := strings.Index(md, heading)
		if at < 0 || at <= prev {
			t.Fatalf("markdown heading %q at %d\n%s", heading, at, md)
		}
		prev = at
	}
	if !strings.Contains(md, "`qwen/a`") {
		t.Fatalf("markdown ids:\n%s", md)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run(append(args, "-format", "json"), &stdout, &stderr); code != 1 {
		t.Fatalf("json exit %d", code)
	}
	var doc outJSON
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout.String())
	}
	if doc.Summary.BundledRows != 3 || doc.Summary.OverThreshold != 1 || doc.Summary.Under != 1 {
		t.Fatalf("summary: %+v", doc.Summary)
	}
	if doc.Summary.ConditionalOverrides != 1 || len(doc.Summary.ReferenceIDsAbsent) != 1 {
		t.Fatalf("summary flags: %+v", doc.Summary)
	}
	if len(doc.Mismatches) != 1 || doc.Mismatches[0].Ratio != "inf" || doc.Mismatches[0].Direction != "under" {
		t.Fatalf("mismatches: %+v", doc.Mismatches)
	}
	if len(doc.TimeVarying) != 1 || doc.TimeVarying[0].Rows[0].Nearest != "off-peak" || doc.TimeVarying[0].Rows[0].Exceeds == nil || *doc.TimeVarying[0].Rows[0].Exceeds {
		t.Fatalf("time varying: %+v", doc.TimeVarying)
	}
	if len(doc.NoOfficialSource) != 1 || doc.NoOfficialSource[0].Prefix != "qwen/" || doc.NoOfficialSource[0].IDs[0] != "qwen/a" {
		t.Fatalf("no source: %+v", doc.NoOfficialSource)
	}
	raw := stdout.String()
	mis := strings.Index(raw, "\n  \"mismatches\"")
	tv := strings.Index(raw, "\n  \"time_varying\"")
	ns := strings.Index(raw, "\n  \"no_official_source\"")
	if mis < 0 || tv < 0 || ns < 0 || mis > tv || tv > ns {
		t.Fatalf("json section order mismatches=%d time_varying=%d no_official_source=%d\n%s", mis, tv, ns, raw)
	}
}

func TestBadInput(t *testing.T) {
	dir := t.TempDir()
	goodRef := filepath.Join(dir, "ref.json")
	if err := os.WriteFile(goodRef, []byte(`{"entries":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	badPrice := filepath.Join(dir, "price.json")
	if err := os.WriteFile(badPrice, []byte(`{"models":[{"id":"a/b","pricing":{"prompt":"nope"}}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dup := filepath.Join(dir, "dup.json")
	if err := os.WriteFile(dup, []byte(`{"entries":[{"ids":["a/b"],"input":1},{"ids":["a/b"],"input":2}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(bundle, []byte(`{"models":[{"id":"a/b","pricing":{"prompt":"0.000001"}}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{name: "missing file", args: []string{"-bundle", filepath.Join(dir, "nope.json"), "-ref", goodRef}},
		{name: "bad format", args: []string{"-bundle", bundle, "-ref", goodRef, "-format", "yaml"}},
		{name: "bad json", args: []string{"-bundle", badJSON, "-ref", goodRef}},
		{name: "bad price", args: []string{"-bundle", badPrice, "-ref", goodRef}},
		{name: "duplicate ref id", args: []string{"-bundle", bundle, "-ref", dup}},
		{name: "extra arg", args: []string{"-bundle", bundle, "-ref", goodRef, "extra"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := run(tc.args, ioDiscard{}, &stderr); code != 2 {
				t.Fatalf("exit %d\n%s", code, stderr.String())
			}
			if stderr.Len() == 0 {
				t.Fatal("expected an error on stderr")
			}
		})
	}

	var stderr bytes.Buffer
	if code := run([]string{"-h"}, ioDiscard{}, &stderr); code != 0 {
		t.Fatalf("help exit %d", code)
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }

func mustAudit(t *testing.T, bundle, ref string, threshold float64) report {
	t.Helper()
	dir := writeFixture(t, bundle, ref)
	rep, err := loadAndAudit(filepath.Join(dir, "bundle.json"), filepath.Join(dir, "ref.json"), threshold)
	if err != nil {
		t.Fatal(err)
	}
	if rep.withOfficial+rep.noSourceTotal()+len(rep.unpricedPresent) != rep.bundled {
		t.Fatalf("official %d + nosource %d + unpriced %d != bundled %d", rep.withOfficial, rep.noSourceTotal(), len(rep.unpricedPresent), rep.bundled)
	}
	under, over := rep.underOver()
	if under+over != len(rep.mismatches) {
		t.Fatalf("split %d+%d != %d", under, over, len(rep.mismatches))
	}
	for _, m := range rep.mismatches {
		if !m.exceeds {
			t.Fatalf("mismatch not exceeding: %+v", m)
		}
		if !m.inf && !(m.ratio > threshold) {
			t.Fatalf("%s ratio %v not above %v", m.id, m.ratio, threshold)
		}
	}
	return rep
}

func writeFixture(t *testing.T, bundle, ref string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), []byte(bundle), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ref.json"), []byte(ref), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func findRow(rows []row, id string) (row, bool) {
	for _, r := range rows {
		if r.id == id {
			return r, true
		}
	}
	return row{}, false
}

func idsOf(rows []row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.id
	}
	return out
}

func fieldByName(t *testing.T, r row, name string) field {
	t.Helper()
	for _, f := range r.fields {
		if f.name == name {
			return f
		}
	}
	t.Fatalf("field %s missing in %+v", name, r.fields)
	return field{}
}

func idSet(t *testing.T, path string, bundle bool) map[string]struct{} {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]struct{}{}
	if bundle {
		var bf bundleFile
		if err := json.Unmarshal(b, &bf); err != nil {
			t.Fatal(err)
		}
		for _, m := range bf.Models {
			out[m.ID] = struct{}{}
		}
		return out
	}
	var rf refFile
	if err := json.Unmarshal(b, &rf); err != nil {
		t.Fatal(err)
	}
	for _, e := range rf.Entries {
		for _, id := range e.IDs {
			out[id] = struct{}{}
		}
	}
	return out
}

func TestExitCodes(t *testing.T) {
	within := `{
		"models": [
			{"id": "m/ok", "pricing": {"prompt": "0.000001", "completion": "0.000002"}}
		]
	}`
	withinRef := `{
		"entries": [
			{"ids": ["m/ok"], "input": 1, "output": 2, "source_url": "https://example.test/ok", "retrieved": "2026-12-07"},
			{"ids": ["missing/plain"], "input": 1, "output": 1, "source_url": "https://example.test/m", "retrieved": "2026-12-07"}
		]
	}`
	dir := writeFixture(t, within, withinRef)
	var stdout, stderr bytes.Buffer
	code := run([]string{"-bundle", filepath.Join(dir, "bundle.json"), "-ref", filepath.Join(dir, "ref.json"), "-format", "text"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("within threshold exit %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning: reference id not in bundle: missing/plain") {
		t.Fatalf("stderr: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "rows > threshold: 0") {
		t.Fatalf("report:\n%s", stdout.String())
	}

	drift := `{
		"models": [
			{"id": "m/low", "pricing": {"prompt": "0.000001", "completion": "0.000001"}}
		]
	}`
	driftRef := `{
		"entries": [
			{"ids": ["m/low"], "input": 8, "output": 1, "source_url": "https://example.test/low", "retrieved": "2026-12-07"}
		]
	}`
	dir = writeFixture(t, drift, driftRef)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"-bundle", filepath.Join(dir, "bundle.json"), "-ref", filepath.Join(dir, "ref.json"), "-format", "text"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("drift exit %d\n%s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "id: m/low") || !strings.Contains(stdout.String(), "rows > threshold: 1") {
		t.Fatalf("report printed before exit:\n%s", stdout.String())
	}
}

func TestUnpricedReference(t *testing.T) {
	bundle := `{
		"models": [
			{"id": "ds/back", "pricing": {"prompt": "0.00000015", "completion": "0.0000006"}},
			{"id": "m/ok", "pricing": {"prompt": "0.000001", "completion": "0.000002"}}
		]
	}`
	ref := `{
		"entries": [
			{"ids": ["ds/gone", "ds/back"], "unpriced": true, "input": 0.15, "output": 0.6, "source_url": "https://example.test/ds", "retrieved": "2026-12-07"},
			{"ids": ["m/ok"], "input": 1, "output": 2, "source_url": "https://example.test/ok", "retrieved": "2026-12-07"},
			{"ids": ["missing/plain"], "input": 1, "output": 1, "source_url": "https://example.test/m", "retrieved": "2026-12-07"}
		]
	}`
	dir := writeFixture(t, bundle, ref)
	var stdout, stderr bytes.Buffer
	code := run([]string{"-bundle", filepath.Join(dir, "bundle.json"), "-ref", filepath.Join(dir, "ref.json"), "-format", "text"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("reappeared unpriced id exit %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stderr.String(), "ds/gone") {
		t.Fatalf("unpriced absence warned:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning: reference id not in bundle: missing/plain") {
		t.Fatalf("plain absence: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "unpriced ids present in bundle: 1") || !strings.Contains(stdout.String(), "ds/back") {
		t.Fatalf("report:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "ds/gone") {
		t.Fatalf("absent unpriced id listed:\n%s", stdout.String())
	}
	// The reappeared row matches the documented rate, so the failure is
	// presence, not a ratio.
	if !strings.Contains(stdout.String(), "rows > threshold: 0") {
		t.Fatalf("matching unpriced row was treated as a ratio drift:\n%s", stdout.String())
	}

	absentOnly := `{
		"models": [
			{"id": "m/ok", "pricing": {"prompt": "0.000001", "completion": "0.000002"}}
		]
	}`
	dir = writeFixture(t, absentOnly, ref)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"-bundle", filepath.Join(dir, "bundle.json"), "-ref", filepath.Join(dir, "ref.json"), "-format", "text"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("deliberately absent exit %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stderr.String(), "ds/gone") || strings.Contains(stderr.String(), "ds/back") {
		t.Fatalf("unpriced ids warned:\n%s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "unpriced ids present in bundle: 0") {
		t.Fatalf("report:\n%s", stdout.String())
	}
}

func TestRealBundleWithinThreshold(t *testing.T) {
	const (
		bundlePath = "../../internal/pricing/openrouter.json"
		refPath    = "official.json"
	)
	rep, err := loadAndAudit(bundlePath, refPath, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.mismatches) != 0 {
		t.Fatalf("%d rows over threshold: %v", len(rep.mismatches), idsOf(rep.mismatches))
	}
	if len(rep.unpricedPresent) != 0 {
		t.Fatalf("unpriced ids priced in the bundle: %v", rep.unpricedPresent)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-bundle", bundlePath, "-ref", refPath, "-format", "text"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
	for _, id := range []string{
		"deepseek/deepseek-v4.1-flash",
		"deepseek/deepseek-v4.1-flash-1017",
		"deepseek/deepseek-v4-flash",
		"deepseek/deepseek-v4-flash-vision-exp",
		"deepseek/deepseek-v4-pro",
		"deepseek/deepseek-v4-pro-0813",
	} {
		if strings.Contains(stderr.String(), id) {
			t.Fatalf("unpriced id warned: %s\n%s", id, stderr.String())
		}
	}
}

func unpricedRefIDs(t *testing.T, path string) map[string]struct{} {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rf refFile
	if err := json.Unmarshal(b, &rf); err != nil {
		t.Fatal(err)
	}
	out := map[string]struct{}{}
	for _, e := range rf.Entries {
		if !e.Unpriced {
			continue
		}
		for _, id := range e.IDs {
			out[id] = struct{}{}
		}
	}
	return out
}

func fieldNames(r row) string {
	names := make([]string, len(r.fields))
	for i, f := range r.fields {
		names[i] = f.name
	}
	return strings.Join(names, ",")
}
