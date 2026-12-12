package ui_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/samplepath"
	"github.com/paulpham157/sdf/internal/ui"
)

var activityMinStart = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

func promptAt(id string, at int64) record.Record {
	return record.Record{
		Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str(id),
		Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(at),
		Attributes: map[string]any{"prompt": "hello"},
		Resource:   map[string]any{},
	}
}

func snapshotActivity(t *testing.T, recs ...record.Record) (days []string, counts map[string]int, undated int, raw string) {
	t.Helper()
	db := openDB(t)
	mustInsert(t, db, recs...)
	srv := startUI(t, db)
	raw = apiSnapshot(t, srv)
	var snap struct {
		ActivityByDay []struct {
			Day      string `json:"day"`
			Sessions int    `json:"sessions"`
		} `json:"activity_by_day"`
		UndatedSessions int `json:"undated_sessions"`
	}
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		t.Fatal(err)
	}
	counts = map[string]int{}
	for _, d := range snap.ActivityByDay {
		days = append(days, d.Day)
		counts[d.Day] = d.Sessions
	}
	return days, counts, snap.UndatedSessions, raw
}

// A 1970 start next to recent sessions must not fill the years in between,
// and that session is undated the same way a missing start is.
func TestSnapshotActivityByDayIgnoresEpochStart(t *testing.T) {
	recent := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	next := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	days, counts, undated, raw := snapshotActivity(t,
		promptAt("epoch", 2_000_000_000),
		promptAt("recent-a", recent.UnixNano()),
		promptAt("recent-b", next.UnixNano()),
	)
	if undated != 1 {
		t.Fatalf("undated_sessions %d, want 1 (the 1970 session)\n%s", undated, raw)
	}
	if len(days) != 3 {
		t.Fatalf("activity_by_day len %d, want 3 (2026-12-10 through 2026-12-12): %v", len(days), days)
	}
	if days[0] != "2026-12-10" || days[len(days)-1] != "2026-12-12" {
		t.Fatalf("series %v, want 2026-12-10 … 2026-12-12", days)
	}
	if counts["2026-12-10"] != 1 || counts["2026-12-11"] != 0 || counts["2026-12-12"] != 1 {
		t.Fatalf("counts %+v", counts)
	}
	if strings.Contains(raw, `"day": "1970-01-01"`) {
		t.Fatalf("1970 day leaked into activity_by_day\n%s", raw)
	}
}

// A start at the minimum instant is a day. One nanosecond earlier, zero,
// and a negative start are undated.
func TestSnapshotActivityByDayMinimumStart(t *testing.T) {
	at := activityMinStart.UnixNano()
	days, counts, undated, raw := snapshotActivity(t,
		promptAt("exact", at),
		promptAt("earlier", at-1),
		promptAt("zero", 0),
		promptAt("negative", -1),
	)
	if undated != 3 {
		t.Fatalf("undated_sessions %d, want 3 (1ns early, zero, negative)\n%s", undated, raw)
	}
	if len(days) != 1 || days[0] != "2020-01-01" || counts["2020-01-01"] != 1 {
		t.Fatalf("series %v counts %+v, want only 2020-01-01 with 1 session", days, counts)
	}
}

// Dated sessions more than the cap apart keep the latest 366 days.
// The session before that window is absent and is not undated.
func TestSnapshotActivityByDayCapsAt366(t *testing.T) {
	latest := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	// 365 days before the latest day is still inside the window.
	inside := latest.AddDate(0, 0, -(ui.ActivityByDayCap - 1))
	// One day earlier is dated, and outside the series.
	outside := latest.AddDate(0, 0, -ui.ActivityByDayCap)
	days, counts, undated, raw := snapshotActivity(t,
		promptAt("outside", outside.UnixNano()),
		promptAt("inside", inside.UnixNano()),
		promptAt("latest", latest.UnixNano()),
	)
	if undated != 0 {
		t.Fatalf("undated_sessions %d, want 0 (the early session is dated, just outside the window)\n%s", undated, raw)
	}
	if len(days) != ui.ActivityByDayCap {
		t.Fatalf("activity_by_day len %d, want %d", len(days), ui.ActivityByDayCap)
	}
	wantLast := latest.UTC().Format("2006-01-02")
	wantFirst := inside.UTC().Format("2006-01-02")
	if days[0] != wantFirst || days[len(days)-1] != wantLast {
		t.Fatalf("series %s … %s, want %s … %s", days[0], days[len(days)-1], wantFirst, wantLast)
	}
	outsideDay := outside.UTC().Format("2006-01-02")
	if counts[outsideDay] != 0 || strings.Contains(raw, `"day": "`+outsideDay+`"`) {
		t.Fatalf("day %s before the window is in the series", outsideDay)
	}
	if counts[wantFirst] != 1 || counts[wantLast] != 1 {
		t.Fatalf("window edges %+v", counts)
	}
}

// Every session undated: the series is an empty array, not null.
func TestSnapshotActivityByDayAllUndatedIsEmptyArray(t *testing.T) {
	days, _, undated, raw := snapshotActivity(t,
		promptAt("epoch", 2_000_000_000),
		promptAt("zero", 0),
		record.Record{
			Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str("none"),
			Name:       record.Str("claude_code.user_prompt"),
			Attributes: map[string]any{"prompt": "hello"},
			Resource:   map[string]any{},
		},
	)
	if undated != 3 {
		t.Fatalf("undated_sessions %d, want 3\n%s", undated, raw)
	}
	if len(days) != 0 {
		t.Fatalf("activity_by_day %v, want none", days)
	}
	if !strings.Contains(raw, `"activity_by_day": []`) {
		t.Fatalf("activity_by_day is not an empty array:\n%s", raw)
	}
}

// tests/samples loaded through otlp.Decode and Store.Insert, the same
// decode the receiver uses. The series stays within the day cap.
func TestSnapshotActivityByDaySamplesStayWithinCap(t *testing.T) {
	dir := samplepath.Dir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var recs []record.Record
	loaded := 0
	for _, entry := range entries {
		name := entry.Name()
		signal := ""
		switch {
		case strings.HasSuffix(name, "_traces.json"):
			signal = "traces"
		case strings.HasSuffix(name, "_logs.json"):
			signal = "logs"
		case strings.HasSuffix(name, "_metrics.json"):
			signal = "metrics"
		default:
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := otlp.Decode(signal, body, "application/json")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		recs = append(recs, rows...)
		loaded++
	}
	if loaded == 0 {
		t.Fatal("no sample files")
	}
	days, _, _, raw := snapshotActivity(t, recs...)
	if len(days) > ui.ActivityByDayCap {
		t.Fatalf("activity_by_day len %d exceeds cap %d (first %s last %s)", len(days), ui.ActivityByDayCap, days[0], days[len(days)-1])
	}
	if len(days) == 0 {
		t.Fatalf("samples produced no dated days\n%s", raw[:min(400, len(raw))])
	}
}

// A 1970 start is not "no start time": the card says so, and the empty
// plot and table use the same words.
func TestOverviewCardEpochSessionIsNotMissingAStart(t *testing.T) {
	db := openDB(t)
	mustInsert(t, db, promptAt("epoch", 2_000_000_000))
	page := renderPage(t, startUI(t, db), "#/overview", "")
	for _, want := range []string{
		"No sessions to plot.",
		"1 session has no start time, or one before 2020-01-01, and is not plotted.",
		"No session started on or after 2020-01-01, so there is nothing to plot.",
	} {
		if !strings.Contains(page.Text, want) && !strings.Contains(page.Markup, want) {
			t.Errorf("overview missing %q\ntext:\n%s", want, page.Text)
		}
	}
	if strings.Contains(page.Text, "had no start time") || strings.Contains(page.Markup, "had no start time") {
		t.Fatalf("page still says the session had no start time:\n%s", page.Text)
	}
	if strings.Contains(page.Markup, "No sessions with a start time.") {
		t.Fatalf("empty table still says %q\n%s", "No sessions with a start time.", page.Markup)
	}
}

// Recent days stay in the headline, and the 1970 session is the undated line.
func TestOverviewCardNamesPlottedDaysAndEarlyStart(t *testing.T) {
	db := openDB(t)
	mustInsert(t, db,
		promptAt("epoch", 2_000_000_000),
		promptAt("recent-a", time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).UnixNano()),
		promptAt("recent-b", time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC).UnixNano()),
	)
	page := renderPage(t, startUI(t, db), "#/overview", "")
	for _, want := range []string{
		"2 sessions started from 2026-12-10 to 2026-12-12 (UTC).",
		"1 session has no start time, or one before 2020-01-01, and is not plotted.",
	} {
		if !strings.Contains(page.Text, want) {
			t.Errorf("overview missing %q\ntext:\n%s", want, page.Text)
		}
	}
}

// A dated session before the 366-day window is not called a dated count,
// and the headline names the window the rows cover.
func TestOverviewCardNamesWindowNotDatedCount(t *testing.T) {
	latest := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	earlier := latest.AddDate(0, 0, -400)
	db := openDB(t)
	mustInsert(t, db,
		promptAt("earlier", earlier.UnixNano()),
		promptAt("latest", latest.UnixNano()),
	)
	page := renderPage(t, startUI(t, db), "#/overview", "")
	windowStart := latest.AddDate(0, 0, -(ui.ActivityByDayCap - 1)).UTC().Format("2006-01-02")
	want := "1 session started from " + windowStart + " to 2026-12-12 (UTC)."
	if !strings.Contains(page.Text, want) {
		t.Fatalf("overview missing %q\ntext:\n%s", want, page.Text)
	}
	if strings.Contains(page.Text, "dated session") {
		t.Fatalf("headline still says dated session:\n%s", page.Text)
	}
}
