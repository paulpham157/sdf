package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
)

// rollbackKind says how init wrote one file, which decides what --rollback
// can prove.
//
//   - owned: init replaces the whole file (Grok's hooks/sdf-session.json,
//     Pi's extensions/sdf-session.js, and a Codex hooks.json that is still
//     the document init creates). No .sdf-bak is a file init created only
//     when the creation ledger still matches these bytes.
//   - append: init appends a TOML block (Grok config.toml, Codex config.toml)
//     unless the file already has that table, in which case init leaves it
//     alone.
//   - merge: init merges JSON (Claude settings.json, Pi settings.json, an
//     existing Codex hooks.json). The user's own hooks are restored only by
//     putting the whole pre-write file back.
//   - qwen: the Qwen settings merge, which has its own writer.
const (
	rollbackOwned  = "owned"
	rollbackAppend = "append"
	rollbackMerge  = "merge"
	rollbackQwen   = "qwen"
)

// rollbackFile is one path sdf init --write may have changed.
type rollbackFile struct {
	path       string
	target     string // resolved file; set while planning
	backupBase string // path whose .sdf-bak is this file's: the caller path, or the target for qwen
	kind       string
	owned      []byte // exact bytes init writes for an owned file
	block      string // the TOML block an append writes
	key        string // top-level TOML key an append refuses to duplicate
	merge      func(map[string]any) (bool, error)
}

type rollbackStep struct {
	file       rollbackFile
	backup     string // empty when the step deletes a file init created
	current    []byte // bytes the plan compared; rechecked before any change
	backupBody []byte // plain .sdf-bak bytes, for a restore step
}

// Rollback undoes one agent's sdf init --write. The newest backup set an
// sdf init <agent> --write recorded that is not rolled back yet is rolled
// back whole with the backup journal, git hooks that command installed
// included; a file changed since then stops it and nothing changes.
//
// With no such set, the .sdf-bak files and ~/.sdf/init-created.json an
// earlier sdf left are used. Every file is planned before any of them
// changes. A file init created is deleted only while it is still the bytes
// init wrote and ~/.sdf/init-created.json records that init created it. A
// matching file with no .sdf-bak and no such record is refused. A file init
// overwrote is restored only from the one plain path.sdf-bak, and only when
// no path.sdf-bak.<stamp> sibling exists and those backup bytes still
// produce the current file. If any file cannot be identified, the command
// names each one and changes nothing. Those changes go through
// Request.Backup. This path leaves git hooks, the telemetry database, and
// the sdf start daemon alone.
func Rollback(req Request) (res Result, err error) {
	if err := normalize(&req); err != nil {
		return Result{}, err
	}
	if msg, ok := RemovedSupportError(req.Agent); ok {
		return Result{}, errors.New(msg)
	}
	files, err := rollbackFiles(req)
	if err != nil {
		return Result{}, err
	}
	run, done, err := beginRun(req.Backup, req.Home, "init "+req.Agent+" --rollback")
	if err != nil {
		return Result{}, err
	}
	defer func() { err = done(err) }()
	if out, ok, err := rollbackJournalSet(req.Agent, run); ok {
		return out, err
	}
	ledger, err := loadCreatedLedger(req.Home)
	if err != nil {
		return Result{}, err
	}
	steps, blocks, err := planRollback(files, req.Endpoint, ledger)
	if err != nil {
		return Result{}, err
	}
	if len(blocks) > 0 {
		return Result{}, errors.New(strings.Join(blocks, "\n"))
	}
	if err := checkRollbackWritable(steps); err != nil {
		return Result{}, err
	}
	if err := recheckRollback(steps); err != nil {
		return Result{}, err
	}
	var b strings.Builder
	forgot := false
	for _, step := range steps {
		if err := applyRollback(run, step); err != nil {
			return Result{Text: b.String()}, fmt.Errorf("%s: %w", step.file.path, err)
		}
		if step.backup == "" {
			ledger.forget(step.file.target)
			forgot = true
			fmt.Fprintf(&b, "removed %s\n", step.file.path)
			continue
		}
		fmt.Fprintf(&b, "restored %s from %s\n", step.file.path, step.backup)
	}
	if forgot {
		_ = ledger.save(run, req.Home)
	}
	if len(steps) == 0 {
		b.WriteString("nothing to roll back\n")
	}
	return Result{Text: b.String(), Wrote: len(steps) > 0}, nil
}

func rollbackFiles(req Request) ([]rollbackFile, error) {
	switch req.Agent {
	case "claude-code":
		return claudeRollbackFiles(req), nil
	case "codex":
		return codexRollbackFiles(req), nil
	case "qwen", "qwen-code":
		return qwenRollbackFiles(req), nil
	case "pi":
		return piRollbackFiles(req), nil
	case "grok":
		return grokRollbackFiles(req), nil
	default:
		return nil, fmt.Errorf("unknown agent %q (%s)", req.Agent, knownAgentsHint())
	}
}

func claudeRollbackFiles(req Request) []rollbackFile {
	env := claudeEnv(req.Endpoint)
	path := filepath.Join(req.Home, ".claude", "settings.json")
	return []rollbackFile{{
		path: path,
		kind: rollbackMerge,
		merge: func(root map[string]any) (bool, error) {
			envChanged, err := mergeStringMap(root, "env", env)
			if err != nil {
				return false, err
			}
			hooksChanged, err := mergeInitHooks(root, "claude-code", claudeHooks(req.Endpoint.base()+"/v1/sessions"))
			if err != nil {
				return false, err
			}
			return envChanged || hooksChanged, nil
		},
	}}
}

func codexRollbackFiles(req Request) []rollbackFile {
	url := req.Endpoint.base() + "/v1/sessions"
	return []rollbackFile{
		{
			path:  filepath.Join(req.CodexHome, "config.toml"),
			kind:  rollbackAppend,
			block: codexBlock(req.Endpoint),
			key:   "otel",
		},
		{
			path:  filepath.Join(req.CodexHome, "hooks.json"),
			kind:  rollbackOwned,
			owned: []byte(codexHooks(url)),
			merge: func(root map[string]any) (bool, error) {
				return mergeInitHooks(root, "codex", codexHookCommands(url))
			},
		},
	}
}

func qwenRollbackFiles(req Request) []rollbackFile {
	return []rollbackFile{{path: qwenUserSettingsPath(req), kind: rollbackQwen}}
}

func piRollbackFiles(req Request) []rollbackFile {
	target := filepath.Join(req.ProjectDir, ".pi", "settings.json")
	extDir := filepath.Join(req.ProjectDir, ".pi", "extensions")
	if req.Global {
		target = filepath.Join(req.Home, ".pi", "agent", "settings.json")
		extDir = filepath.Join(req.Home, ".pi", "agent", "extensions")
	}
	otel := piOtel(req.Endpoint)
	return []rollbackFile{
		{
			path: target,
			kind: rollbackMerge,
			merge: func(root map[string]any) (bool, error) {
				return mergeAnyMap(root, "otel", otel)
			},
		},
		{
			path:  filepath.Join(extDir, "sdf-session.js"),
			kind:  rollbackOwned,
			owned: []byte(piExtension(req.Endpoint.base() + "/v1/sessions")),
		},
	}
}

func grokRollbackFiles(req Request) []rollbackFile {
	return []rollbackFile{
		{
			path:  filepath.Join(req.GrokHome, "config.toml"),
			kind:  rollbackAppend,
			block: grokBlock(req.Endpoint),
			key:   "telemetry",
		},
		{
			path:  filepath.Join(req.GrokHome, "hooks", "sdf-session.json"),
			kind:  rollbackOwned,
			owned: []byte(grokHooks(req.Endpoint.base() + "/v1/sessions")),
		},
	}
}

// planRollback plans every file before any change. A block is one file that
// cannot be restored or deleted; the command reports all of them and writes
// nothing. A file that is absent, or that init would have left unchanged, is
// neither a step nor a block.
func planRollback(files []rollbackFile, ep Endpoint, ledger *createdLedger) ([]rollbackStep, []string, error) {
	var steps []rollbackStep
	var blocks []string
	for _, file := range files {
		step, ok, block, err := planOneRollback(file, ep, ledger)
		if err != nil {
			return nil, nil, err
		}
		if block != "" {
			blocks = append(blocks, block)
			continue
		}
		if ok {
			steps = append(steps, step)
		}
	}
	return steps, blocks, nil
}

// planOneRollback plans one file. ok is true when the file should be
// restored or deleted. block is set when this file stops the whole command.
// An error is a problem reading the directory, not a file the user edited.
func planOneRollback(file rollbackFile, ep Endpoint, ledger *createdLedger) (rollbackStep, bool, string, error) {
	target, err := backup.ResolveTarget(file.path)
	if err != nil {
		return rollbackStep{}, false, "", err
	}
	file.target = target
	// Qwen stores .sdf-bak beside the resolved file. Every other agent
	// stores it beside the path the caller passed (the symlink, when the
	// config is a link). Messages keep the caller's path.
	file.backupBase = file.path
	if file.kind == rollbackQwen {
		file.backupBase = target
	}
	current, err := os.ReadFile(target)
	if os.IsNotExist(err) {
		return rollbackStep{}, false, "", nil
	}
	if err != nil {
		return rollbackStep{}, false, "", readErr(file.path, err)
	}
	// Codex hooks.json is the owned document when init created it or
	// replaced the whole file, and a merge when the user already had hooks.
	if file.merge != nil && file.kind == rollbackOwned && !bytes.Equal(current, file.owned) {
		file.kind = rollbackMerge
	}
	plain, siblings, err := rollbackBackupSet(file.backupBase)
	if err != nil {
		return rollbackStep{}, false, "", err
	}
	var step rollbackStep
	var ok bool
	var block string
	switch file.kind {
	case rollbackOwned:
		step, ok, block, err = planOwnedRollback(file, current, plain, siblings, ledger)
	case rollbackAppend:
		step, ok, block, err = planAppendRollback(file, current, plain, siblings, ledger)
	case rollbackMerge:
		step, ok, block, err = planMergeRollback(file, current, plain, siblings, ledger)
	case rollbackQwen:
		step, ok, block, err = planQwenRollback(file, current, plain, siblings, ep, ledger)
	default:
		return rollbackStep{}, false, "", fmt.Errorf("internal: unknown rollback kind %q", file.kind)
	}
	if err != nil || block != "" || !ok {
		return step, ok, block, err
	}
	step.current = bytes.Clone(current)
	if step.backup != "" && plain != nil {
		step.backupBody = bytes.Clone(plain.body)
	}
	return step, true, "", nil
}

// rollbackBackupSet reads the plain path.sdf-bak, when it exists, and lists
// every path.sdf-bak.<stamp> or path.sdf-bak.N sibling. More than the one
// plain backup means the pre-write file cannot be identified.
func rollbackBackupSet(path string) (*rollbackBackup, []string, error) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	prefix := filepath.Base(path) + ".sdf-bak"
	var plain *rollbackBackup
	var siblings []string
	for _, entry := range entries {
		name := entry.Name()
		full := filepath.Join(dir, name)
		if name == prefix {
			body, err := os.ReadFile(full)
			if err != nil {
				return nil, nil, readErr(full, err)
			}
			plain = &rollbackBackup{path: full, body: body}
			continue
		}
		if strings.HasPrefix(name, prefix+".") {
			siblings = append(siblings, full)
		}
	}
	return plain, siblings, nil
}

// rollbackBackup is the one plain .sdf-bak beside the file. An sdf from
// before the backup journal used that name for the first free backup. A
// later write, which never overwrote an older backup, used
// path.sdf-bak.<stamp> or, for Qwen, path.sdf-bak.N.
type rollbackBackup struct {
	path string
	body []byte
}

// refuseSiblings reports every timestamped or numbered backup. The command
// uses only a lone plain .sdf-bak.
func refuseSiblings(file string, siblings []string) (rollbackStep, bool, string, error) {
	if len(siblings) == 0 {
		return rollbackStep{}, false, "", nil
	}
	return rollbackStep{}, false, fmt.Sprintf("%s has more than one .sdf-bak, so the file from before this sdf init write cannot be identified; it was not changed", file), nil
}

func planOwnedRollback(file rollbackFile, current []byte, plain *rollbackBackup, siblings []string, ledger *createdLedger) (rollbackStep, bool, string, error) {
	if !bytes.Equal(current, file.owned) {
		return rollbackStep{}, false, fmt.Sprintf("%s is not the file this sdf init would write for this endpoint; it was not changed", file.path), nil
	}
	if step, ok, block, err := refuseSiblings(file.path, siblings); block != "" || err != nil {
		return step, ok, block, err
	}
	if plain == nil {
		if ledger.has(file.target, current) {
			return rollbackStep{file: file}, true, "", nil
		}
		return rollbackStep{}, false, unprovenCreate(file.path), nil
	}
	return rollbackStep{file: file, backup: plain.path}, true, "", nil
}

func planAppendRollback(file rollbackFile, current []byte, plain *rollbackBackup, siblings []string, ledger *createdLedger) (rollbackStep, bool, string, error) {
	// No backup of any kind. An existing table whose bytes are not the
	// block is a file init leaves unchanged. A file that is only the block
	// is one init created, and only the ledger proves that. A longer file
	// that ends in the block is an append whose .sdf-bak is gone.
	if plain == nil && len(siblings) == 0 {
		if bytes.Equal(current, []byte(file.block)) {
			if ledger.has(file.target, current) {
				return rollbackStep{file: file}, true, "", nil
			}
			return rollbackStep{}, false, unprovenCreate(file.path), nil
		}
		if appendWithoutBackup(current, file.block) {
			return rollbackStep{}, false, fmt.Sprintf("%s has no .sdf-bak that is the file from before this sdf init write; it was not changed", file.path), nil
		}
		has, err := tomlHasKey(current, file.key)
		if err != nil {
			return rollbackStep{}, false, fmt.Sprintf("%s is not valid TOML (%v); it was not changed", file.path, err), nil
		}
		if has {
			return rollbackStep{}, false, "", nil
		}
		return rollbackStep{}, false, fmt.Sprintf("%s is not the file this sdf init would write for this endpoint; it was not changed", file.path), nil
	}
	// An older timestamped backup beside a table init never wrote does not
	// block the other files. A file this write changed needs exactly one
	// plain .sdf-bak.
	if plain == nil {
		has, err := tomlHasKey(current, file.key)
		if err == nil && has && !bytes.Equal(current, []byte(file.block)) {
			return rollbackStep{}, false, "", nil
		}
	}
	if step, ok, block, err := refuseSiblings(file.path, siblings); block != "" || err != nil {
		return step, ok, block, err
	}
	has, err := tomlHasKey(plain.body, file.key)
	if err != nil || has || !bytes.Equal(current, appendInitBlock(plain.body, file.block)) {
		return rollbackStep{}, false, fmt.Sprintf("%s has no .sdf-bak that is the file from before this sdf init write; it was not changed", file.path), nil
	}
	return rollbackStep{file: file, backup: plain.path}, true, "", nil
}

func planMergeRollback(file rollbackFile, current []byte, plain *rollbackBackup, siblings []string, ledger *createdLedger) (rollbackStep, bool, string, error) {
	fresh, err := mergeInitBytes(nil, file.merge)
	if err != nil {
		return rollbackStep{}, false, "", fmt.Errorf("%s: %w", file.path, err)
	}
	changed, err := mergeWouldChange(current, file.merge)
	if err != nil {
		return rollbackStep{}, false, "", fmt.Errorf("%s: %w", file.path, err)
	}
	// No backup of any kind. A file init would leave unchanged is skipped.
	// A file that is exactly the merge of an empty document is one init created.
	if plain == nil && len(siblings) == 0 {
		if bytes.Equal(current, fresh) {
			if ledger.has(file.target, current) {
				return rollbackStep{file: file}, true, "", nil
			}
			return rollbackStep{}, false, unprovenCreate(file.path), nil
		}
		if !changed {
			return rollbackStep{}, false, "", nil
		}
		return rollbackStep{}, false, fmt.Sprintf("%s has no .sdf-bak that is the file from before this sdf init write; it was not changed", file.path), nil
	}
	// A leftover timestamped backup beside a file init would not change
	// does not block the other files.
	if plain == nil && !changed && !bytes.Equal(current, fresh) {
		return rollbackStep{}, false, "", nil
	}
	if step, ok, block, err := refuseSiblings(file.path, siblings); block != "" || err != nil {
		return step, ok, block, err
	}
	expected, err := mergeInitBytes(plain.body, file.merge)
	if err != nil || !bytes.Equal(current, expected) {
		return rollbackStep{}, false, fmt.Sprintf("%s has no .sdf-bak that is the file from before this sdf init write; it was not changed", file.path), nil
	}
	return rollbackStep{file: file, backup: plain.path}, true, "", nil
}

func planQwenRollback(file rollbackFile, current []byte, plain *rollbackBackup, siblings []string, ep Endpoint, ledger *createdLedger) (rollbackStep, bool, string, error) {
	fresh, err := qwenRollbackBytes(nil, false, ep)
	if err != nil {
		return rollbackStep{}, false, "", fmt.Errorf("%s: %w", file.path, err)
	}
	_, _, _, changed, err := qwenMerge(current, true, ep)
	if err != nil {
		return rollbackStep{}, false, "", fmt.Errorf("%s: %w", file.path, err)
	}
	if plain == nil && len(siblings) == 0 {
		if bytes.Equal(current, fresh) {
			if ledger.has(file.target, current) {
				return rollbackStep{file: file}, true, "", nil
			}
			return rollbackStep{}, false, unprovenCreate(file.path), nil
		}
		if !changed {
			return rollbackStep{}, false, "", nil
		}
		return rollbackStep{}, false, fmt.Sprintf("%s has no .sdf-bak that is the file from before this sdf init write; it was not changed", file.path), nil
	}
	if plain == nil && !changed && !bytes.Equal(current, fresh) {
		return rollbackStep{}, false, "", nil
	}
	if step, ok, block, err := refuseSiblings(file.path, siblings); block != "" || err != nil {
		return step, ok, block, err
	}
	expected, err := qwenRollbackBytes(plain.body, true, ep)
	if err != nil || !bytes.Equal(current, expected) {
		return rollbackStep{}, false, fmt.Sprintf("%s has no .sdf-bak that is the file from before this sdf init write; it was not changed", file.path), nil
	}
	return rollbackStep{file: file, backup: plain.path}, true, "", nil
}

// checkRollbackWritable refuses before any change when a file to restore or
// delete cannot be written. A delete only needs the file itself to be
// removable, which checkWritable covers for a regular file this user owns.
func checkRollbackWritable(steps []rollbackStep) error {
	for _, step := range steps {
		if err := checkWritable(step.file.path); err != nil {
			return err
		}
	}
	return nil
}

// appendInitBlock is the file init writes when it appends block to existing.
// A missing or empty file is just block. existing is not modified.
func appendInitBlock(existing []byte, block string) []byte {
	if len(bytes.TrimSpace(existing)) == 0 {
		return []byte(block)
	}
	body := append([]byte{}, existing...)
	if !bytes.HasSuffix(body, []byte("\n")) {
		body = append(body, '\n')
	}
	body = append(body, '\n')
	body = append(body, []byte(block)...)
	return body
}

// mergeInitBytes is the file a JSON init merge would write for existing.
// Nil existing is a new file.
func mergeInitBytes(existing []byte, merge func(map[string]any) (bool, error)) ([]byte, error) {
	root := map[string]any{}
	var order *keyOrder
	indent := "  "
	if len(bytes.TrimSpace(existing)) > 0 {
		if !json.Valid(existing) {
			return nil, errors.New("it is not JSON")
		}
		var err error
		root, order, err = decodeSettings(existing)
		if err != nil {
			return nil, err
		}
		indent = detectIndent(existing)
	}
	if _, err := merge(root); err != nil {
		return nil, err
	}
	return encodeSettings(root, order, indent)
}

func mergeWouldChange(existing []byte, merge func(map[string]any) (bool, error)) (bool, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		_, err := merge(map[string]any{})
		return err == nil, err
	}
	if !json.Valid(existing) {
		return false, errors.New("it is not JSON")
	}
	root, _, err := decodeSettings(existing)
	if err != nil {
		return false, err
	}
	return merge(root)
}

func qwenRollbackBytes(existing []byte, exists bool, ep Endpoint) ([]byte, error) {
	merged, _, _, _, err := qwenMerge(existing, exists, ep)
	return merged, err
}

// unprovenCreate is the block for a file that matches what init would write
// and has no .sdf-bak, when the creation ledger does not record it.
func unprovenCreate(path string) string {
	return path + " matches what sdf init would write but has no .sdf-bak and no record that init created it, so rollback will not delete it; it was not changed (delete it yourself if you want it gone)"
}

// appendWithoutBackup reports a file that ends in the block init appends
// and is longer than that block. That is an overwrite whose plain .sdf-bak
// (the only copy of the prefix) is missing. A table init left unchanged
// does not end in the block, and a file created from nothing is the block alone.
func appendWithoutBackup(current []byte, block string) bool {
	suffix := []byte("\n" + block)
	return len(current) > len(suffix) && bytes.HasSuffix(current, suffix)
}

// recheckRollback re-reads every planned target, and each restore's backup,
// after the writable check and before the first change. Any drift names the
// file and leaves every file as it was.
func recheckRollback(steps []rollbackStep) error {
	for _, step := range steps {
		body, err := os.ReadFile(step.file.target)
		if err != nil {
			return fmt.Errorf("%s changed between planning and applying rollback (%v); nothing was changed", step.file.path, err)
		}
		if !bytes.Equal(body, step.current) {
			return fmt.Errorf("%s changed between planning and applying rollback; nothing was changed", step.file.path)
		}
		if step.backup == "" {
			continue
		}
		bak, err := os.ReadFile(step.backup)
		if err != nil {
			return fmt.Errorf("%s changed between planning and applying rollback (%v); nothing was changed", step.file.path, err)
		}
		if !bytes.Equal(bak, step.backupBody) {
			return fmt.Errorf("%s changed between planning and applying rollback; nothing was changed", step.file.path)
		}
	}
	return nil
}

// applyRollback deletes a file init created, or writes the .sdf-bak bytes
// back with the .sdf-bak's mode (the mode the file had before init) and
// then removes that .sdf-bak. A symlinked path is written through and stays.
func applyRollback(run *backup.Run, step rollbackStep) error {
	if step.backup == "" {
		return run.Remove(step.file.target)
	}
	if _, err := run.Write(backup.Write{Path: step.file.path, Body: step.backupBody, Mode: fileMode(step.backup, 0o600), Exact: true}); err != nil {
		return err
	}
	return run.Remove(step.backup)
}

// rollbackJournalSet rolls back the newest backup set of sdf init <agent>
// --write that is not rolled back yet. ok is false when the journal has no
// such set.
func rollbackJournalSet(agent string, run *backup.Run) (Result, bool, error) {
	journal := run.Journal()
	sets, err := journal.Sets()
	if err != nil {
		return Result{}, true, err
	}
	i := slices.IndexFunc(sets, func(s backup.Set) bool {
		return s.Label == initLabel(agent) && s.State != backup.StateRolledBack
	})
	if i < 0 {
		return Result{}, false, nil
	}
	set := sets[i]
	out, err := journal.Rollback(set.ID, backup.RollbackOptions{Command: run.Command()})
	var drift *backup.DriftError
	if errors.As(err, &drift) {
		return Result{}, true, fmt.Errorf("%w\nTo roll it back anyway and keep the current files in a new backup set, run: sdf rollback %s --force", err, set.ID)
	}
	if err != nil {
		return Result{}, true, err
	}
	var b strings.Builder
	for _, f := range out.Restored {
		fmt.Fprintf(&b, "restored %s\n", f.Path)
	}
	for _, f := range out.Removed {
		fmt.Fprintf(&b, "removed %s\n", f.Path)
	}
	if out.Rollback == "" {
		fmt.Fprintf(&b, "rolled back %s; every file was already as it was before\n", set.ID)
	} else {
		fmt.Fprintf(&b, "rolled back %s; undo with: sdf rollback %s\n", set.ID, out.Rollback)
	}
	return Result{Text: b.String(), Wrote: out.Rollback != ""}, true, nil
}
