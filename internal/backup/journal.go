// Package backup owns every change sdf makes to a user file. Before a file is
// overwritten, removed or created, its current bytes are copied into a backup
// set in the backup journal, and Journal.Rollback puts a set back.
package backup

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	manifestName = "set.json"
	filesDir     = "files"
	markerName   = "rolled-back"
	prunedPrefix = ".pruned-"
	idLayout     = "20060102-150405"
)

var now = time.Now

// SetID names one backup set: YYYYMMDD-HHMMSS-NN in UTC.
type SetID string

var setIDPattern = regexp.MustCompile(`^\d{8}-\d{6}-\d{2,}$`)

// ParseSetID accepts only the set id shape, so a user-supplied id never
// carries a path separator to the filesystem.
func ParseSetID(s string) (SetID, error) {
	if !setIDPattern.MatchString(s) {
		return "", fmt.Errorf("%q is not a backup set id (want YYYYMMDD-HHMMSS-NN)", s)
	}
	if _, err := time.Parse(idLayout, s[:len(idLayout)]); err != nil {
		return "", fmt.Errorf("%q is not a backup set id: %v", s, err)
	}
	return SetID(s), nil
}

func (id SetID) time() time.Time {
	t, _ := time.Parse(idLayout, string(id)[:len(idLayout)])
	return t
}

func compareIDs(a, b SetID) int {
	if c := strings.Compare(string(a)[:len(idLayout)], string(b)[:len(idLayout)]); c != 0 {
		return c
	}
	seqA, seqB := string(a)[len(idLayout)+1:], string(b)[len(idLayout)+1:]
	if len(seqA) != len(seqB) {
		return len(seqA) - len(seqB)
	}
	return strings.Compare(seqA, seqB)
}

type State string

const (
	StateComplete   State = "complete"
	StateOpen       State = "open"
	StateRolledBack State = "rolled-back"
)

type Action string

const (
	ActionCreated   Action = "created"
	ActionOverwrote Action = "overwrote"
	ActionRemoved   Action = "removed"
)

// Set is the published view of one backup set (`sdf rollback --json`).
type Set struct {
	ID         SetID     `json:"id"`
	Time       time.Time `json:"time"`
	Command    string    `json:"command"`
	State      State     `json:"state"`
	RollbackOf *SetID    `json:"rollback_of"`
	Bytes      int64     `json:"bytes"`
	Files      []File    `json:"files"`
	Label      string    `json:"-"`
}

type File struct {
	Path         string `json:"path"`
	Action       Action `json:"action"`
	Backup       string `json:"backup"`
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
	Target       string `json:"-"`
}

type manifest struct {
	ID          string       `json:"id"`
	Time        string       `json:"time"`
	Version     string       `json:"sdf_version"`
	Command     string       `json:"command"`
	Label       string       `json:"label,omitempty"`
	RollbackOf  string       `json:"rollback_of,omitempty"`
	Closed      bool         `json:"closed"`
	Dirs        []string     `json:"dirs,omitempty"`
	RemovedDirs []removedDir `json:"removed_dirs,omitempty"`
	Files       []fileEntry  `json:"files"`
	// Uses lists files this command kept using and did not change. A later
	// rollback does not delete them while this set is still in effect.
	Uses []string `json:"uses,omitempty"`
}

type removedDir struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
}

type fileState struct {
	Exists bool   `json:"exists"`
	SHA256 string `json:"sha256,omitempty"`
	Mode   uint32 `json:"mode,omitempty"`
}

type fileEntry struct {
	Path      string     `json:"path"`
	Target    string     `json:"target"`
	Before    fileState  `json:"before"`
	Copy      string     `json:"copy,omitempty"`
	After     fileState  `json:"after"`
	Pending   bool       `json:"pending,omitempty"`
	PrevAfter *fileState `json:"prev_after,omitempty"`
	seq       int
	lastOp    int
}

func (e fileEntry) action() Action {
	switch {
	case !e.Before.Exists:
		return ActionCreated
	case !e.After.Exists:
		return ActionRemoved
	default:
		return ActionOverwrote
	}
}

type Journal struct {
	dir string
}

// Open names the journal at dir (sdfhome.BackupsDir). Nothing is created
// until a run changes its first file.
func Open(dir string) Journal {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return Journal{dir: dir}
}

func (j Journal) Dir() string {
	return j.dir
}

func (j Journal) setDir(id SetID) string {
	return filepath.Join(j.dir, string(id))
}

func (j Journal) read(id SetID) (manifest, error) {
	body, err := os.ReadFile(filepath.Join(j.setDir(id), manifestName))
	if errors.Is(err, fs.ErrNotExist) {
		return manifest{}, fmt.Errorf("no backup set %s in %s", id, j.dir)
	}
	if err != nil {
		return manifest{}, err
	}
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return manifest{}, fmt.Errorf("backup set %s: %s: %w", id, manifestName, err)
	}
	if m.ID != string(id) {
		return manifest{}, fmt.Errorf("backup set %s: %s names set %q", id, manifestName, m.ID)
	}
	for _, e := range m.Files {
		if e.Copy != "" && (!strings.HasPrefix(e.Copy, filesDir+"/") || !filepath.IsLocal(filepath.FromSlash(e.Copy))) {
			return manifest{}, fmt.Errorf("backup set %s: %s names a copy outside the set (%q)", id, manifestName, e.Copy)
		}
	}
	return m.withPaths(fromWirePath), nil
}

// A path is bytes and JSON is UTF-8. A path that is not valid UTF-8 is
// stored as base64 behind a NUL, which no path can hold.
const rawPathPrefix = "\x00base64:"

func wirePath(path string) string {
	if utf8.ValidString(path) {
		return path
	}
	return rawPathPrefix + base64.StdEncoding.EncodeToString([]byte(path))
}

func fromWirePath(wire string) string {
	encoded, ok := strings.CutPrefix(wire, rawPathPrefix)
	if !ok {
		return wire
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return wire
	}
	return string(raw)
}

func (m manifest) withPaths(convert func(string) string) manifest {
	m.Dirs = slices.Clone(m.Dirs)
	for i := range m.Dirs {
		m.Dirs[i] = convert(m.Dirs[i])
	}
	m.RemovedDirs = slices.Clone(m.RemovedDirs)
	for i := range m.RemovedDirs {
		m.RemovedDirs[i].Path = convert(m.RemovedDirs[i].Path)
	}
	m.Files = slices.Clone(m.Files)
	for i := range m.Files {
		m.Files[i].Path, m.Files[i].Target = convert(m.Files[i].Path), convert(m.Files[i].Target)
	}
	m.Uses = slices.Clone(m.Uses)
	for i := range m.Uses {
		m.Uses[i] = convert(m.Uses[i])
	}
	return m
}

func (j Journal) marker(id SetID) (SetID, bool) {
	body, err := os.ReadFile(filepath.Join(j.setDir(id), markerName))
	if err != nil {
		return "", false
	}
	return SetID(strings.TrimSpace(string(body))), true
}

func (j Journal) view(id SetID, m manifest) (Set, error) {
	at, err := time.Parse(time.RFC3339, m.Time)
	if err != nil {
		return Set{}, err
	}
	s := Set{ID: id, Time: at.UTC(), Command: m.Command, Label: m.Label, Files: []File{}}
	switch _, rolledBack := j.marker(id); {
	case rolledBack:
		s.State = StateRolledBack
	case m.Closed:
		s.State = StateComplete
	default:
		s.State = StateOpen
	}
	if m.RollbackOf != "" {
		of := SetID(m.RollbackOf)
		s.RollbackOf = &of
	}
	for _, e := range m.Files {
		f := j.fileView(id, e)
		if f.Backup != "" {
			if info, err := os.Lstat(f.Backup); err == nil {
				s.Bytes += info.Size()
			}
		}
		s.Files = append(s.Files, f)
	}
	return s, nil
}

func (j Journal) fileView(id SetID, e fileEntry) File {
	f := File{
		Path:         e.Path,
		Target:       e.Target,
		Action:       e.action(),
		BeforeSHA256: e.Before.SHA256,
		AfterSHA256:  e.After.SHA256,
	}
	if e.Copy != "" {
		f.Backup = filepath.Join(j.setDir(id), filepath.FromSlash(e.Copy))
	}
	return f
}

// Sets lists the journal newest first. A directory whose name is not a set
// id, or whose set.json cannot be read, is skipped.
func (j Journal) Sets() ([]Set, error) {
	ids, err := j.ids()
	if err != nil {
		return nil, err
	}
	sets := []Set{}
	for _, id := range ids {
		m, err := j.read(id)
		if err != nil {
			continue
		}
		s, err := j.view(id, m)
		if err != nil {
			continue
		}
		sets = append(sets, s)
	}
	slices.SortFunc(sets, func(a, b Set) int { return compareIDs(b.ID, a.ID) })
	return sets, nil
}

func (j Journal) ids() ([]SetID, error) {
	entries, err := os.ReadDir(j.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []SetID
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		if id, err := ParseSetID(ent.Name()); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Prune removes the named sets from the journal. Every id is checked before
// any set is removed. A user file is never touched.
func (j Journal) Prune(ids []SetID) error {
	var once []SetID
	for _, id := range ids {
		if !slices.Contains(once, id) {
			once = append(once, id)
		}
	}
	ids = once
	for _, id := range ids {
		if _, err := ParseSetID(string(id)); err != nil {
			return err
		}
		if info, err := os.Lstat(j.setDir(id)); err != nil || !info.IsDir() {
			return fmt.Errorf("no backup set %s in %s", id, j.dir)
		}
	}
	if err := j.refuseInUse(ids); err != nil {
		return err
	}
	j.sweepPruned()
	for _, id := range ids {
		if err := j.prune(id); err != nil {
			return err
		}
	}
	return nil
}

// PruneBefore removes every set whose id time is before t and returns their
// ids, oldest first.
func (j Journal) PruneBefore(t time.Time) ([]SetID, error) {
	ids, err := j.ids()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(ids, compareIDs)
	var doomed []SetID
	for _, id := range ids {
		if id.time().Before(t) {
			doomed = append(doomed, id)
		}
	}
	if err := j.refuseInUse(doomed); err != nil {
		return nil, err
	}
	j.sweepPruned()
	var pruned []SetID
	for _, id := range doomed {
		if err := j.prune(id); err != nil {
			return pruned, err
		}
		pruned = append(pruned, id)
	}
	return pruned, nil
}

func (j Journal) prune(id SetID) error {
	gone := filepath.Join(j.dir, prunedPrefix+string(id))
	if err := os.Rename(j.setDir(id), gone); err != nil {
		return err
	}
	return os.RemoveAll(gone)
}

func (j Journal) sweepPruned() {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), prunedPrefix) {
			_ = os.RemoveAll(filepath.Join(j.dir, ent.Name()))
		}
	}
}

func (j Journal) claim(at time.Time) (SetID, string, error) {
	prefix := at.Format(idLayout) + "-"
	ids, err := j.ids()
	if err != nil {
		return "", "", err
	}
	next := 1
	for _, id := range ids {
		if seq, ok := strings.CutPrefix(string(id), prefix); ok {
			if n, err := strconv.Atoi(seq); err == nil && n >= next {
				next = n + 1
			}
		}
	}
	for range 1000 {
		id := SetID(fmt.Sprintf("%s%02d", prefix, next))
		dir := j.setDir(id)
		err := mkdirPrivate(dir)
		if errors.Is(err, fs.ErrExist) {
			next++
			continue
		}
		if err != nil {
			return "", "", err
		}
		return id, dir, nil
	}
	return "", "", fmt.Errorf("no free backup set id for %s in %s", at.Format(idLayout), j.dir)
}
