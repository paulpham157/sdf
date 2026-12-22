// Package report joins one task, its evidence, and its verdicts from the
// ledger. It reads. It does not append, and it does not open the telemetry
// store.
//
// An attempt is the evidence and the verdict that share one verification
// id for that task. Evidence joins on payload verification_id. A verdict
// joins on its ledger id, which is that same verification id. Evidence
// with no verification_id is its own attempt, named by its ledger id.
// An evidence or verdict row that is not a JSON object, or whose task_id
// is not a string, cannot be attributed. It is named in Messages and left
// out. The report prints stored task_hash and evidence hashes as they
// were written. It does not compare them with other rows.
//
// Every scalar in the report is a traced value: the JSON value and the
// ledger seq it was read from. The ledger object on a record is that
// entry's seq, kind, id, and payload hash. The verdict hash is ledger.hash
// on the verdict.
package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/ledger"
)

const (
	kindTask     ledger.Kind = "sdf.task/v1"
	kindEvidence ledger.Kind = "sdf.evidence/v1"
	kindVerdict  ledger.Kind = "sdf.verdict/v1"

	// NoAttemptMessage is the report text when the task has no evidence
	// and no verdict.
	NoAttemptMessage = "no attempt is recorded for this task"
)

// NoVerdictMessage is the report text when an attempt has evidence and
// no verdict. id is the verification id, quoted when it is not safe to
// print raw.
func NoVerdictMessage(id string) string {
	return "attempt " + ledger.Safe(id) + " has no verdict"
}

// ErrTaskNotFound means the ledger has no sdf.task/v1 row with that id.
var ErrTaskNotFound = errors.New("task is not in the ledger")

// Reader is the ledger surface a report uses. *ledger.Store implements it.
type Reader interface {
	Verify(context.Context) (ledger.Report, error)
	GetBySeq(context.Context, int64) ([]byte, ledger.Entry, error)
}

// Report is one task and the attempts recorded for it.
type Report struct {
	Task     any      `json:"task"`
	Attempts []any    `json:"attempts"`
	Messages []string `json:"messages"`
}

// traced is one scalar taken from a single ledger entry.
type traced struct {
	Value json.RawMessage `json:"value"`
	Seq   int64           `json:"seq"`
}

type stored struct {
	raw   json.RawMessage
	entry ledger.Entry
}

type attempt struct {
	evidence []stored
	verdict  *stored
	minSeq   int64
}

// Build reads the ledger and joins taskID. The chain must verify. A
// missing task is ErrTaskNotFound. A payload that is not a JSON object,
// on the task or on an evidence or verdict row, is an error: the report
// does not guess which task a broken row belongs to.
func Build(ctx context.Context, r Reader, taskID string) (Report, error) {
	if err := ledger.ValidID(taskID); err != nil {
		return Report{}, err
	}
	verified, err := r.Verify(ctx)
	if err != nil {
		return Report{}, err
	}
	if !verified.OK {
		return Report{}, errors.New("ledger chain is broken")
	}
	if verified.Empty || verified.Head == nil {
		return Report{}, ErrTaskNotFound
	}

	var task stored
	var found bool
	var evidence []stored
	var verdicts []stored
	var skipped []string
	for seq := int64(0); seq <= verified.Head.Seq; seq++ {
		payload, entry, err := r.GetBySeq(ctx, seq)
		if err != nil {
			return Report{}, err
		}
		switch entry.Kind {
		case kindTask:
			if entry.ID == taskID {
				task = stored{raw: payload, entry: entry}
				found = true
			}
		case kindEvidence, kindVerdict:
			id, omitted := takeTaskRow(payload, entry)
			if omitted != "" {
				skipped = append(skipped, omitted)
				continue
			}
			if id != taskID {
				continue
			}
			if entry.Kind == kindEvidence {
				evidence = append(evidence, stored{raw: payload, entry: entry})
			} else {
				verdicts = append(verdicts, stored{raw: payload, entry: entry})
			}
		}
	}
	if !found {
		return Report{}, ErrTaskNotFound
	}

	taskNode, err := project(task)
	if err != nil {
		return Report{}, fmt.Errorf("task %q: %w", taskID, err)
	}
	attempts, messages, err := join(taskID, evidence, verdicts)
	if err != nil {
		return Report{}, err
	}
	messages = append(messages, skipped...)
	if attempts == nil {
		attempts = []any{}
	}
	if messages == nil {
		messages = []string{}
	}
	return Report{Task: taskNode, Attempts: attempts, Messages: messages}, nil
}

// takeTaskRow returns the row's task id. The second result is a message
// when the row cannot be attributed, and is empty when the row simply
// belongs to no task (no task_id). A missing task_id is not an error: the
// row is not this task.
func takeTaskRow(payload []byte, entry ledger.Entry) (string, string) {
	obj, err := decodeObject(payload)
	if err != nil {
		return "", omitRow(entry, "payload is not a JSON object")
	}
	raw, ok := obj["task_id"]
	if !ok {
		return "", ""
	}
	var id string
	if err := json.Unmarshal(raw, &id); err != nil || id == "" {
		return "", omitRow(entry, "task_id is not a string")
	}
	return id, ""
}

func omitRow(entry ledger.Entry, why string) string {
	return fmt.Sprintf("seq %d (%s %s) was not included: %s", entry.Seq, ledger.Safe(string(entry.Kind)), ledger.Safe(entry.ID), why)
}

func join(taskID string, evidence, verdicts []stored) ([]any, []string, error) {
	groups := map[string]*attempt{}
	var order []string
	add := func(id string, seq int64) *attempt {
		g, ok := groups[id]
		if !ok {
			g = &attempt{minSeq: seq}
			groups[id] = g
			order = append(order, id)
			return g
		}
		if seq < g.minSeq {
			g.minSeq = seq
		}
		return g
	}
	for _, row := range evidence {
		id, err := attemptID(row, false)
		if err != nil {
			return nil, nil, err
		}
		g := add(id, row.entry.Seq)
		g.evidence = append(g.evidence, row)
	}
	for _, row := range verdicts {
		id, err := attemptID(row, true)
		if err != nil {
			return nil, nil, err
		}
		g := add(id, row.entry.Seq)
		if g.verdict != nil {
			return nil, nil, fmt.Errorf("task %q: attempt %q has two verdicts", taskID, id)
		}
		g.verdict = &row
	}
	sort.SliceStable(order, func(i, j int) bool {
		return groups[order[i]].minSeq < groups[order[j]].minSeq
	})

	var messages []string
	if len(order) == 0 {
		messages = append(messages, NoAttemptMessage)
	}
	out := make([]any, 0, len(order))
	for _, id := range order {
		g := groups[id]
		node := map[string]any{}
		evs := make([]any, 0, len(g.evidence))
		for _, row := range g.evidence {
			projected, err := project(row)
			if err != nil {
				return nil, nil, fmt.Errorf("task %q: %w", taskID, err)
			}
			evs = append(evs, projected)
		}
		node["evidence"] = evs
		if g.verdict != nil {
			projected, err := project(*g.verdict)
			if err != nil {
				return nil, nil, fmt.Errorf("task %q: %w", taskID, err)
			}
			markMissingCostUnknown(projected, g.verdict.entry.Seq)
			node["verdict"] = projected
		} else {
			messages = append(messages, NoVerdictMessage(id))
		}
		out = append(out, node)
	}
	return out, messages, nil
}

func attemptID(row stored, verdict bool) (string, error) {
	obj, err := decodeObject(row.raw)
	if err != nil {
		return "", fmt.Errorf("seq %d (%q %q): payload is not a JSON object", row.entry.Seq, row.entry.Kind, row.entry.ID)
	}
	if verdict {
		return row.entry.ID, nil
	}
	if raw, ok := obj["verification_id"]; ok {
		var id string
		if err := json.Unmarshal(raw, &id); err != nil || id == "" {
			return "", fmt.Errorf("seq %d (%q %q): verification_id is not a string", row.entry.Seq, row.entry.Kind, row.entry.ID)
		}
		return id, nil
	}
	return row.entry.ID, nil
}

func project(row stored) (map[string]any, error) {
	node, err := trace(row.raw, row.entry.Seq)
	if err != nil {
		return nil, fmt.Errorf("seq %d (%q %q): %w", row.entry.Seq, row.entry.Kind, row.entry.ID, err)
	}
	obj, ok := node.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("seq %d (%q %q): payload is not a JSON object", row.entry.Seq, row.entry.Kind, row.entry.ID)
	}
	obj["ledger"] = map[string]any{
		"seq":  leaf(rawJSON(row.entry.Seq), row.entry.Seq),
		"kind": leaf(rawJSON(string(row.entry.Kind)), row.entry.Seq),
		"id":   leaf(rawJSON(row.entry.ID), row.entry.Seq),
		"hash": leaf(rawJSON(row.entry.Hash), row.entry.Seq),
	}
	return obj, nil
}

func trace(raw json.RawMessage, seq int64) (any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, errors.New("empty JSON")
	}
	switch raw[0] {
	case '{':
		obj, err := decodeObject(raw)
		if err != nil {
			return nil, err
		}
		out := map[string]any{}
		for k, v := range obj {
			if skipKey(k) {
				continue
			}
			child, err := trace(v, seq)
			if err != nil {
				return nil, err
			}
			out[k] = child
		}
		return out, nil
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, err
		}
		out := make([]any, len(arr))
		for i, v := range arr {
			child, err := trace(v, seq)
			if err != nil {
				return nil, err
			}
			out[i] = child
		}
		return out, nil
	default:
		return leaf(raw, seq), nil
	}
}

func skipKey(k string) bool {
	return k == "ledger"
}

func markMissingCostUnknown(node map[string]any, seq int64) {
	raw, ok := node["cost"]
	if !ok || nullLeaf(raw) {
		node["cost"] = map[string]any{
			"usd":   unknownLeaf(seq),
			"basis": unknownLeaf(seq),
		}
		return
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return
	}
	if _, ok := obj["usd"]; !ok || nullLeaf(obj["usd"]) {
		obj["usd"] = unknownLeaf(seq)
	}
	if _, ok := obj["basis"]; !ok || nullLeaf(obj["basis"]) {
		obj["basis"] = unknownLeaf(seq)
	}
}

func nullLeaf(v any) bool {
	t, ok := v.(traced)
	return ok && bytes.Equal(bytes.TrimSpace(t.Value), []byte("null"))
}

func unknownLeaf(seq int64) traced {
	return leaf(rawJSON("unknown"), seq)
}

func leaf(raw json.RawMessage, seq int64) traced {
	return traced{Value: bytes.TrimSpace(raw), Seq: seq}
}

func rawJSON(v any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func decodeObject(payload []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, errors.New("not an object")
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("object key is not a string")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out[key] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}

// Write prints rep as markdown (format "md") or indented JSON ("json").
func Write(w io.Writer, rep Report, format string) error {
	switch format {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	case "md":
		return writeMarkdown(w, rep)
	default:
		return fmt.Errorf("format %q", format)
	}
}

func writeMarkdown(w io.Writer, rep Report) error {
	var b strings.Builder
	b.WriteString("task\n")
	task, ok := rep.Task.(map[string]any)
	if !ok {
		return errors.New("task is not an object")
	}
	writeMap(&b, "  ", task)
	b.WriteString("attempts\n")
	for _, item := range rep.Attempts {
		obj, ok := item.(map[string]any)
		if !ok {
			return errors.New("attempt is not an object")
		}
		b.WriteString("  -\n")
		writeMap(&b, "    ", obj)
	}
	if len(rep.Messages) > 0 {
		b.WriteString("messages\n")
		for _, m := range rep.Messages {
			fmt.Fprintf(&b, "  - %s\n", m)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeMap(b *strings.Builder, indent string, m map[string]any) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		writeKeyed(b, indent, k, m[k])
	}
}

func writeKeyed(b *strings.Builder, indent, key string, v any) {
	key = ledger.Safe(key)
	if t, ok := v.(traced); ok {
		fmt.Fprintf(b, "%s%s: %s (seq %d)\n", indent, key, displayRaw(t.Value), t.Seq)
		return
	}
	fmt.Fprintf(b, "%s%s\n", indent, key)
	switch n := v.(type) {
	case map[string]any:
		writeMap(b, indent+"  ", n)
	case []any:
		writeArray(b, indent+"  ", n)
	}
}

func writeArray(b *strings.Builder, indent string, arr []any) {
	for _, item := range arr {
		if t, ok := item.(traced); ok {
			fmt.Fprintf(b, "%s- %s (seq %d)\n", indent, displayRaw(t.Value), t.Seq)
			continue
		}
		b.WriteString(indent + "-\n")
		switch n := item.(type) {
		case map[string]any:
			writeMap(b, indent+"  ", n)
		case []any:
			writeArray(b, indent+"  ", n)
		}
	}
}

func displayRaw(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return ledger.Safe(s)
		}
	}
	return ledger.Safe(string(raw))
}
