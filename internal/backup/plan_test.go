package backup

import (
	"encoding/json"
	"errors"
	"testing"
	"unicode/utf8"
)

func TestRollbackPlan(t *testing.T) {
	gone := fileState{}
	old := fileState{Exists: true, SHA256: "old", Mode: 0o644}
	oldLocked := fileState{Exists: true, SHA256: "old", Mode: 0o600}
	sdf := fileState{Exists: true, SHA256: "sdf", Mode: 0o644}
	sdfLocked := fileState{Exists: true, SHA256: "sdf", Mode: 0o600}
	mine := fileState{Exists: true, SHA256: "mine", Mode: 0o644}

	tests := []struct {
		name    string
		entry   fileEntry
		now     fileState
		target  string
		want    stepKind
		drifted string
	}{
		{"overwritten file still as sdf wrote it", fileEntry{Before: old, After: sdf}, sdf, "", stepRestore, ""},
		{"overwritten file the user chmodded", fileEntry{Before: old, After: sdf}, sdfLocked, "", stepRestore, ""},
		{"overwritten file already put back", fileEntry{Before: old, After: sdf}, old, "", stepSkip, ""},
		{"overwritten file edited", fileEntry{Before: old, After: sdf}, mine, "", stepDrift, "was changed after sdf wrote it"},
		{"overwritten file deleted", fileEntry{Before: old, After: sdf}, gone, "", stepDrift, "was deleted after sdf changed it"},
		{"created file untouched", fileEntry{Before: gone, After: sdf}, sdf, "", stepDelete, ""},
		{"created file already deleted", fileEntry{Before: gone, After: sdf}, gone, "", stepSkip, ""},
		{"created file edited", fileEntry{Before: gone, After: sdf}, mine, "", stepDrift, "was changed after sdf wrote it"},
		{"removed file still gone", fileEntry{Before: old, After: gone}, gone, "", stepRestore, ""},
		{"removed file created again", fileEntry{Before: old, After: gone}, mine, "", stepDrift, "was created again after sdf removed it"},
		{"mode-only change still in place", fileEntry{Before: oldLocked, After: old}, old, "", stepRestore, ""},
		{"link now points elsewhere", fileEntry{Before: old, After: sdf}, sdf, "/elsewhere", stepDrift, "now resolves to /elsewhere"},
		{"second write died before it landed", fileEntry{Before: old, After: mine, PrevAfter: &sdf}, sdf, "", stepRestore, ""},
		{"rewrite of a removed file died before it landed", fileEntry{Before: old, After: sdf, PrevAfter: &gone}, gone, "", stepRestore, ""},
		{"second write landed", fileEntry{Before: old, After: mine, PrevAfter: &sdf}, mine, "", stepRestore, ""},
		{"second write died and the user edited", fileEntry{Before: old, After: sdf, PrevAfter: &sdfLocked}, mine, "", stepDrift, "was changed after sdf wrote it"},
		{"unfinished command, file still as sdf left it", fileEntry{Before: old, After: sdf, Pending: true}, sdf, "", stepRestore, ""},
		{"unfinished command, file as before", fileEntry{Before: old, After: old, Pending: true}, old, "", stepSkip, ""},
		{"unfinished command, file changed", fileEntry{Before: old, After: old, Pending: true}, sdf, "", stepDrift, "was being changed by a command that did not finish"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.entry.Path, tc.entry.Target = "/h/link", "/h/file"
			target := tc.target
			if target == "" {
				target = tc.entry.Target
			}
			look := func(path string) (observed, error) {
				if path != tc.entry.Path {
					t.Fatalf("looked at %q, want the recorded path %q", path, tc.entry.Path)
				}
				return observed{Target: target, State: tc.now}, nil
			}
			steps, err := planRollback(manifest{Files: []fileEntry{tc.entry}}, look)
			if err != nil {
				t.Fatal(err)
			}
			if len(steps) != 1 || steps[0].kind != tc.want || steps[0].reason != tc.drifted {
				t.Fatalf("plan = %+v, want kind %d reason %q", steps, tc.want, tc.drifted)
			}
		})
	}
}

func TestRollbackPlanStopsOnUnreadableFile(t *testing.T) {
	boom := errors.New("permission denied")
	m := manifest{Files: []fileEntry{{Path: "/h/a", Target: "/h/a"}}}
	_, err := planRollback(m, func(string) (observed, error) { return observed{}, boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
}

func TestSetJSONPathsKeepBytesThatAreNotUTF8(t *testing.T) {
	for _, path := range []string{"/home/me/.grok/config.toml", "/home/caf\xe9/.pi/settings.json", "/h/\xff\xfe", ""} {
		wire := wirePath(path)
		if !utf8.ValidString(wire) {
			t.Fatalf("wirePath(%q) = %q, which JSON cannot hold", path, wire)
		}
		if got := fromWirePath(wire); got != path {
			t.Fatalf("fromWirePath(wirePath(%q)) = %q", path, got)
		}
	}
	if got := wirePath("/home/me/.gitconfig"); got != "/home/me/.gitconfig" {
		t.Fatalf("a UTF-8 path is stored as %q", got)
	}

	m := manifest{
		Dirs:        []string{"/h/\xe9"},
		RemovedDirs: []removedDir{{Path: "/h/\xe9/old", Mode: 0o755}},
		Files:       []fileEntry{{Path: "/h/\xe9/link", Target: "/h/\xe9/file"}},
	}
	body, err := json.Marshal(m.withPaths(wirePath))
	if err != nil {
		t.Fatal(err)
	}
	var read manifest
	if err := json.Unmarshal(body, &read); err != nil {
		t.Fatal(err)
	}
	read = read.withPaths(fromWirePath)
	if read.Dirs[0] != m.Dirs[0] || read.RemovedDirs[0] != m.RemovedDirs[0] || read.Files[0].Path != m.Files[0].Path || read.Files[0].Target != m.Files[0].Target {
		t.Fatalf("set.json gave back %+v, want %+v", read, m)
	}
	if m.Dirs[0] != "/h/\xe9" {
		t.Fatal("withPaths changed the manifest it was called on")
	}
}
