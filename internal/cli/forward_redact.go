package cli

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/paulpham157/sdf/internal/egress"
	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

const (
	forwardPolicy      = "selective+value-scan"
	forwardEnvelope    = "sdf.redactor"
	forwardEventID     = "sdf.event_id"
	forwardShortestCap = 2 << 10
)

var forwardRulesetSHA256 = func() string {
	sum := sha256.Sum256([]byte(forwardPolicy + "\x00" + hookScanRulesetSHA256() + "\x00" + strings.Join(record.RedactedKeys, "\x00")))
	return hex.EncodeToString(sum[:])
}()

var errForwardRedact = errors.New("redactor failed")

// forwardRedact runs the redactor under forwardRedactTimeout. An error, a
// panic, or a timeout yields no bytes.
func forwardRedact(signal string, msg proto.Message, remote bool, limit int) ([][]byte, error) {
	type result struct {
		out [][]byte
		err error
	}
	done := make(chan result, 1)
	fault := forwardRedactFault
	go func() {
		defer func() {
			if recover() != nil {
				done <- result{err: errForwardRedact}
			}
		}()
		if fault != nil {
			if err := fault(); err != nil {
				done <- result{err: err}
				return
			}
		}
		out, err := forwardEncode(signal, msg, remote, limit)
		done <- result{out, err}
	}()
	timer := time.NewTimer(forwardRedactTimeout)
	defer timer.Stop()
	select {
	case r := <-done:
		if r.err != nil {
			return nil, r.err
		}
		return r.out, nil
	case <-timer.C:
		return nil, errForwardRedact
	}
}

type forwardScrubber struct {
	counts map[string]int
	home   func(string) string
}

func (f *forwardScrubber) scan(s string) string {
	out, _ := scanText(s, f.counts)
	return out
}

// scanDeep also looks inside JSON text, where escapes can hide a secret
// from the patterns.
func (f *forwardScrubber) scanDeep(s string) string {
	if t := strings.TrimSpace(s); len(t) > 1 && (t[0] == '{' || t[0] == '[') && strings.Contains(t, `\`) {
		dec := json.NewDecoder(strings.NewReader(t))
		dec.UseNumber()
		var doc any
		if dec.Decode(&doc) == nil {
			if _, err := dec.Token(); err == io.EOF {
				inner := &forwardScrubber{counts: map[string]int{}, home: f.home}
				changed := false
				doc = inner.walk(doc, func(v string) string {
					next := inner.clean(v)
					changed = changed || next != v
					return next
				})
				if changed {
					var buf bytes.Buffer
					enc := json.NewEncoder(&buf)
					enc.SetEscapeHTML(false)
					if enc.Encode(doc) == nil {
						for id, n := range inner.counts {
							f.counts[id] += n
						}
						s = strings.TrimSuffix(buf.String(), "\n")
					}
				}
			}
		}
	}
	return f.scan(s)
}

func (f *forwardScrubber) clean(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	s = f.scanDeep(s)
	if f.home != nil {
		s = f.home(s)
	}
	return s
}

func (f *forwardScrubber) ptr(s *string) *string {
	if s == nil {
		return nil
	}
	return record.Str(f.clean(*s))
}

func (f *forwardScrubber) walk(v any, fn func(string) string) any {
	switch t := v.(type) {
	case string:
		return fn(t)
	case []any:
		out := make([]any, len(t))
		for i, c := range t {
			out[i] = f.walk(c, fn)
		}
		return out
	case map[string]any:
		return f.walkMap(t, fn)
	}
	return v
}

func (f *forwardScrubber) walkMap(m map[string]any, fn func(string) string) map[string]any {
	out := make(map[string]any, len(m)+1)
	for k, c := range m {
		out[fn(k)] = f.walk(c, fn)
	}
	return out
}

// beforeCap scans text that selective storage may cut, so that a cut
// cannot leave half a secret the patterns no longer match.
func (f *forwardScrubber) beforeCap(s string) string {
	if len(s) <= forwardShortestCap {
		return s
	}
	return f.scanDeep(s)
}

func forwardStripEnvelope(m map[string]any) {
	for k := range m {
		if k == forwardEnvelope || strings.HasPrefix(k, forwardEnvelope+".") {
			delete(m, k)
		}
	}
}

func forwardEncode(signal string, msg proto.Message, remote bool, limit int) ([][]byte, error) {
	dropped := otlp.DropBytes(msg)
	recs, err := otlp.DecodeRequest(signal, msg)
	if err != nil || len(recs) == 0 {
		return nil, err
	}
	var home func(string) string
	if remote {
		home = egress.HomeRewriter()
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	prefix := hex.EncodeToString(nonce[:]) + "-"

	var groups []otlp.Group
	var scrubs []*forwardScrubber
	index := map[uintptr]int{}
	for i, rec := range recs {
		// The decoder shares one resource map among its records.
		key := reflect.ValueOf(rec.Resource).Pointer()
		g, ok := index[key]
		if !ok {
			g = len(groups)
			index[key] = g
			forwardStripEnvelope(rec.Resource)
			scrubs = append(scrubs, &forwardScrubber{counts: map[string]int{}, home: home})
			groups = append(groups, otlp.Group{})
		}
		f := scrubs[g]
		forwardStripEnvelope(rec.Attributes)
		if rec.SessionID != nil && !otlp.HasSession(rec.Attributes) && !otlp.HasSession(rec.Resource) &&
			!(signal == "traces" && rec.Attributes["session_id"] != nil && rec.ServiceName != nil && (*rec.ServiceName == "grok" || *rec.ServiceName == "grok-cli")) {
			// Scope attributes are not forwarded.
			rec.Attributes["session.id"] = *rec.SessionID
		}
		for k, v := range rec.Attributes {
			rec.Attributes[k] = f.walk(v, f.beforeCap)
		}
		if rec.StatusMessage != nil {
			rec.StatusMessage = record.Str(f.beforeCap(*rec.StatusMessage))
		}
		rec = record.Redact([]record.Record{rec})[0]
		if groups[g].Resource == nil {
			groups[g].Resource = f.walkMap(rec.Resource, f.clean)
		}
		rec.Resource = groups[g].Resource
		rec.Attributes = f.walkMap(rec.Attributes, f.clean)
		rec.Name, rec.Body = f.ptr(rec.Name), f.ptr(rec.Body)
		rec.StatusMessage, rec.MetricUnit = f.ptr(rec.StatusMessage), f.ptr(rec.MetricUnit)
		if forwardNeedsID(rec) {
			rec.Attributes[forwardEventID] = prefix + strconv.Itoa(i)
		}
		groups[g].Records = append(groups[g].Records, rec)
	}
	if dropped > 0 {
		scrubs[0].counts["bytes-value"] += dropped
	}
	for g := range groups {
		counts, err := json.Marshal(scrubs[g].counts)
		if err != nil {
			return nil, err
		}
		res := groups[g].Resource
		res[forwardEnvelope+".version"] = hookScanVersion
		res[forwardEnvelope+".ruleset_sha256"] = forwardRulesetSHA256
		res[forwardEnvelope+".policy"] = forwardPolicy
		res[forwardEnvelope+".counts"] = string(counts)
	}
	return forwardSplit(signal, groups, limit)
}

// forwardNeedsID reports a record the server could store twice on replay.
func forwardNeedsID(rec record.Record) bool {
	if rec.Signal == "traces" {
		return false
	}
	key := store.DedupKey(rec)
	if key == "" {
		return true
	}
	if strings.HasPrefix(key, "evt:") {
		return false
	}
	// The server stamps its own time on these, and drops an
	// event_time_unix_nano that is stale by the time it arrives.
	if rec.Name != nil && strings.HasPrefix(*rec.Name, "sdf.session.") {
		return true
	}
	_, stamped := rec.Attributes["event_time_unix_nano"]
	return stamped
}

// forwardSplit halves a batch that outgrew the body limit.
func forwardSplit(signal string, groups []otlp.Group, limit int) ([][]byte, error) {
	body, err := otlp.Encode(signal, groups)
	if err != nil {
		return nil, err
	}
	if len(body) <= limit {
		return [][]byte{body}, nil
	}
	total := 0
	for _, g := range groups {
		total += len(g.Records)
	}
	if total < 2 {
		return [][]byte{body}, nil
	}
	var left, right []otlp.Group
	half := total / 2
	for _, g := range groups {
		n := min(half, len(g.Records))
		half -= n
		if n > 0 {
			left = append(left, otlp.Group{Resource: g.Resource, Records: g.Records[:n]})
		}
		if n < len(g.Records) {
			right = append(right, otlp.Group{Resource: g.Resource, Records: g.Records[n:]})
		}
	}
	a, err := forwardSplit(signal, left, limit)
	if err != nil {
		return nil, err
	}
	b, err := forwardSplit(signal, right, limit)
	return append(a, b...), err
}
