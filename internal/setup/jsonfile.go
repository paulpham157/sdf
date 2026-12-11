package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

// beginRun returns run, or, when run is nil, a new run on the backup journal
// under home. done closes a run beginRun began and is a no-op otherwise.
func beginRun(run *backup.Run, home, command string) (*backup.Run, func(error) error, error) {
	if run != nil {
		return run, func(err error) error { return err }, nil
	}
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		return nil, nil, err
	}
	run = backup.Open(dir).Begin(command)
	return run, func(err error) error {
		if _, cerr := run.Close(); cerr != nil && err == nil {
			return cerr
		}
		return err
	}, nil
}

// undoStep puts back the files run changed after mark and adds an undo
// failure to cause.
func undoStep(run *backup.Run, mark backup.Mark, cause error) error {
	if err := run.UndoSince(mark); err != nil {
		return fmt.Errorf("%w; undoing this init's files also failed: %v", cause, err)
	}
	return cause
}

// A settings file is decoded with UseNumber, so integers wider than a float64
// keep every digit. Its key order is read from the token stream and replayed
// on encode: keys that were in the file keep their place, and keys sdf adds
// follow in sorted order. Strings are encoded with SetEscapeHTML(false), so
// & < > stay as written. Indentation follows the file's first indented line
// (two spaces for a new file). Insignificant whitespace and \u escapes of
// printable characters are not kept byte for byte.

// keyOrder is the member order of one JSON object or the element orders of
// one array, as it appeared in the file.
type keyOrder struct {
	keys   []string
	fields map[string]*keyOrder
	items  []*keyOrder
}

func decodeSettings(body []byte) (map[string]any, *keyOrder, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, nil, err
	}
	if root == nil {
		root = map[string]any{}
	}
	order, err := readKeyOrder(json.NewDecoder(bytes.NewReader(body)))
	if err != nil {
		return nil, nil, err
	}
	return root, order, nil
}

func readKeyOrder(dec *json.Decoder) (*keyOrder, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil, nil
	}
	order := &keyOrder{}
	switch delim {
	case '{':
		order.fields = map[string]*keyOrder{}
		for dec.More() {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := tok.(string)
			if !ok {
				return nil, fmt.Errorf("object key %v is not a string", tok)
			}
			child, err := readKeyOrder(dec)
			if err != nil {
				return nil, err
			}
			if _, dup := order.fields[key]; !dup {
				order.keys = append(order.keys, key)
			}
			order.fields[key] = child
		}
	case '[':
		for dec.More() {
			child, err := readKeyOrder(dec)
			if err != nil {
				return nil, err
			}
			order.items = append(order.items, child)
		}
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return order, nil
}

func encodeSettings(root map[string]any, order *keyOrder, indent string) ([]byte, error) {
	var compact bytes.Buffer
	if err := encodeOrdered(&compact, root, order); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact.Bytes(), "", indent); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func encodeOrdered(buf *bytes.Buffer, value any, order *keyOrder) error {
	switch v := value.(type) {
	case map[string]any:
		buf.WriteByte('{')
		for i, key := range orderedKeys(v, order) {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := encodeLeaf(buf, key); err != nil {
				return err
			}
			buf.WriteByte(':')
			var child *keyOrder
			if order != nil {
				child = order.fields[key]
			}
			if err := encodeOrdered(buf, v[key], child); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case []any:
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			var child *keyOrder
			if order != nil && i < len(order.items) {
				child = order.items[i]
			}
			if err := encodeOrdered(buf, item, child); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		return encodeLeaf(buf, value)
	}
}

func orderedKeys(m map[string]any, order *keyOrder) []string {
	keys := make([]string, 0, len(m))
	seen := make(map[string]bool, len(m))
	if order != nil {
		for _, key := range order.keys {
			if _, ok := m[key]; ok && !seen[key] {
				keys = append(keys, key)
				seen[key] = true
			}
		}
	}
	var added []string
	for key := range m {
		if !seen[key] {
			added = append(added, key)
		}
	}
	sort.Strings(added)
	return append(keys, added...)
}

func encodeLeaf(buf *bytes.Buffer, value any) error {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return err
	}
	// Encode ends every value with a newline.
	buf.Truncate(buf.Len() - 1)
	return nil
}

// detectIndent returns the leading whitespace of the first indented line, or
// two spaces.
func detectIndent(body []byte) string {
	for _, line := range strings.Split(string(body), "\n")[1:] {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" || len(trimmed) == len(line) {
			continue
		}
		return line[:len(line)-len(trimmed)]
	}
	return "  "
}

// jsonEqual compares two values by their JSON meaning, so a json.Number read
// from the file equals the int sdf would write, and maps compare by content.
func jsonEqual(a, b any) bool {
	na, errA := normalizeJSON(a)
	nb, errB := normalizeJSON(b)
	if errA != nil || errB != nil {
		return false
	}
	return reflect.DeepEqual(na, nb)
}

func normalizeJSON(v any) (any, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// planJSON reads path, applies merge, and returns the bytes that --write
// would put there. changed is false when merge reports no change. It does
// not touch the filesystem beyond reading path.
func planJSON(path string, merge func(map[string]any) (bool, error)) ([]byte, bool, error) {
	root, order, indent, changed, err := planMerge(path, merge)
	if err != nil {
		return nil, false, err
	}
	encoded, err := encodeSettings(root, order, indent)
	if err != nil {
		return nil, false, err
	}
	return encoded, changed, nil
}

func planMerge(path string, merge func(map[string]any) (bool, error)) (map[string]any, *keyOrder, string, bool, error) {
	root := map[string]any{}
	var order *keyOrder
	indent := "  "
	if body, err := os.ReadFile(path); err == nil {
		if !json.Valid(body) {
			return nil, nil, "", false, fmt.Errorf("%s is not JSON; it was not changed", path)
		}
		root, order, err = decodeSettings(body)
		if err != nil {
			return nil, nil, "", false, fmt.Errorf("%s: %w", path, err)
		}
		indent = detectIndent(body)
	} else if !os.IsNotExist(err) {
		return nil, nil, "", false, readErr(path, err)
	}
	changed, err := merge(root)
	if err != nil {
		return nil, nil, "", false, err
	}
	return root, order, indent, changed, nil
}

// previewJSON is the dry-run text for a JSON merge. It shows only the keys
// sdf manages (the paths in shape, with the merged values), never the rest of
// the file, which can hold API keys in env or mcpServers.
func previewJSON(path string, merge func(map[string]any) (bool, error), shape map[string]any) string {
	root, order, _, changed, err := planMerge(path, merge)
	if err != nil {
		return fmt.Sprintf("not written: %v. --write will refuse.\n", err)
	}
	if !changed {
		return path + " already has these values (not written)\n"
	}
	managed := restrictTo(root, shape)
	encoded, err := encodeSettings(managed, order, "  ")
	if err != nil {
		return fmt.Sprintf("not written: %v\n", err)
	}
	others := 0
	for key := range root {
		if _, ok := shape[key]; !ok {
			others++
		}
	}
	note := "Keys sdf does not manage are kept as they are and not shown."
	if others > 0 {
		note = fmt.Sprintf("%d other top-level key(s), and keys sdf does not manage inside these objects, are kept as they are and not shown.", others)
	}
	return fmt.Sprintf("not written (pass --write to update %s; %s).\nsdf would set:\n%s%s\n", path, backupNote, encoded, note)
}

// backupNote ends every dry-run line that names a file --write would change.
const backupNote = "an existing file is first backed up to ~/.sdf/backups, and sdf rollback undoes the write"

// restrictTo returns the parts of merged named by shape: an object in shape
// recurses, any other value takes merged's value whole.
func restrictTo(merged, shape map[string]any) map[string]any {
	out := map[string]any{}
	for key, want := range shape {
		have, ok := merged[key]
		if !ok {
			continue
		}
		wantMap, wantObj := want.(map[string]any)
		haveMap, haveObj := have.(map[string]any)
		if wantObj && haveObj {
			out[key] = restrictTo(haveMap, wantMap)
			continue
		}
		out[key] = have
	}
	return out
}

func mergeJSON(run *backup.Run, path string, write bool, merge func(map[string]any) (bool, error)) (string, error) {
	if !write {
		return "not written (pass --write to update " + path + "; " + backupNote + ")\n", nil
	}
	encoded, changed, err := planJSON(path, merge)
	if err != nil {
		return "", err
	}
	if !changed {
		return path + " already has these values\n", nil
	}
	fallback := os.FileMode(0o600)
	if strings.Contains(path, string(filepath.Separator)+".pi"+string(filepath.Separator)) {
		fallback = 0o644
	}
	return replaceFile(run, path, encoded, fallback)
}

// checkWritable refuses a target that exists and that we may not write. It
// opens the file write-only without truncating, so nothing changes. Root
// passes that open on any mode, so a file with no write bit at all (0400,
// 0444) is refused too: the owner marked it read-only on purpose. Whether
// the file exists or not, the directories the write needs are probed (see
// checkDirs), so a missing file under an unwritable directory is refused
// here too. As root, a symlink that resolves outside the agent's config dir
// and $HOME is refused (replaceFile only warns about it otherwise), so root
// is not steered into writing an arbitrary file.
func checkWritable(path string) error {
	target, err := backup.ResolveTarget(path)
	if err != nil {
		return err
	}
	if msg := linkEscape(path, target); msg != "" && runningAsRoot() {
		return fmt.Errorf("%s; refusing to write through it as root (run sdf as the user who owns it, or point the link inside $HOME); it was not changed", msg)
	}
	info, err := os.Stat(target)
	if os.IsNotExist(err) {
		if msg := danglingOutside(path, target); msg != "" {
			return errors.New(msg)
		}
		return checkDirs(path, target)
	}
	if err != nil {
		return readErr(path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file; it was not changed", path)
	}
	if perm := info.Mode().Perm(); perm == 0 {
		return fmt.Errorf("%s has no permissions at all (mode 0000); fix its permissions (chmod u+rw) and rerun; it was not changed", path)
	} else if perm&0o222 == 0 {
		return fmt.Errorf("%s is read-only (mode %04o); it was not changed", path, perm)
	}
	f, err := os.OpenFile(target, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("%s is not writable (%v); it was not changed", path, trimPathErr(err))
	}
	if err := f.Close(); err != nil {
		return err
	}
	return checkDirs(path, target)
}

func trimPathErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// checkAllWritable runs checkWritable on every file one init writes, before
// it writes any, so a read-only second file, or a missing one under an
// unwritable directory, does not leave the first one changed.
//
// This is a precheck, not a transaction. Between it and the rename another
// process can change a mode, a directory, or a link (TOCTOU). The write
// still fails safely then (temp file removed, target unchanged). A file
// this same init already wrote is put back by Run from the backup set.
func checkAllWritable(paths ...string) error {
	for _, path := range paths {
		if err := checkWritable(path); err != nil {
			return err
		}
	}
	return nil
}

// replaceFile writes body to path through run, which backs up an existing
// file first. A symlinked path is written through: the link stays and its
// target gets the new bytes; a link to a missing file creates that file. The
// target's permission bits are kept, and its owner and group when the
// process may set them; a new file gets fallback. A read-only target is
// refused before anything is written. If the write fails, path is left as it
// was.
//
// The rename gives the target a new inode, so other hard links to the old
// file keep the old bytes, and extended attributes and ACLs are not copied.
func replaceFile(run *backup.Run, path string, body []byte, fallback os.FileMode) (string, error) {
	if err := checkWritable(path); err != nil {
		return "", err
	}
	target, err := backup.ResolveTarget(path)
	if err != nil {
		return "", err
	}
	warning := ""
	if msg := linkEscape(path, target); msg != "" {
		warning = "warning: " + msg + "; sdf wrote through it\n"
	}
	links := hardLinks(path)
	if _, err := run.Write(backup.Write{Path: path, Body: body, Mode: fallback}); err != nil {
		return "", err
	}
	text := "wrote " + path + "\n" + warning
	if links > 1 {
		text += fmt.Sprintf("note: %s had %d hard links; the other links still hold the old contents\n", path, links)
	}
	return text, nil
}

func fileMode(path string, fallback os.FileMode) os.FileMode {
	info, err := os.Stat(path)
	if err != nil {
		return fallback
	}
	return info.Mode().Perm()
}
