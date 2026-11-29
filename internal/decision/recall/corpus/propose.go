package corpus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall/judge"
)

// SystemPrompt is the rubric sent as the system message. The user
// message is the session case JSON.
func SystemPrompt() string {
	return `You propose ground-truth decision labels for one coding session. Rubric ` + PromptVersion + `. Return one JSON object and no other text.

The user message is one session. turns are log lines. When content is false, bodies were removed and you must abstain. commits are lowercase 40-character SHAs recorded in the session. recorded is what was already stored. It is not ground truth. Do not copy it unless those exact words appear in a turn body.

A decision statement must be an exact substring of one turn body. Do not paraphrase and do not write a sentence that is not in a body. status is hypothesis or decision. id is 1-128 letters, digits, dot, underscore, or dash. A link's commit must be one of commits, and its decision must be one of the decision ids in this response.

When content is false, or no turn body states a choice, set abstain to true and use empty arrays.

Each reason is one sentence of at most 400 characters, with no line break. Do not include secrets, keys, or a transcript.

JSON shape:
{"abstain":false,"reason":"","decisions":[{"id":"","statement":"","status":"decision","reason":""}],"links":[{"commit":"","decision":"","reason":""}]}

Do not add fields.`
}

// Proposal is a validated set of proposed labels. An abstention has
// empty decisions and links.
type Proposal struct {
	Abstain   bool       `json:"abstain"`
	Reason    string     `json:"reason"`
	Decisions []Proposed `json:"decisions"`
	Links     []Proposed `json:"links"`
}

// Proposed is one decision or one link. Decision fields are set for a
// decision. Commit and Decision are set for a link. Reason is required.
type Proposed struct {
	ID        string `json:"id,omitempty"`
	Statement string `json:"statement,omitempty"`
	Status    string `json:"status,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Decision  string `json:"decision,omitempty"`
	Reason    string `json:"reason"`
}

// Result is one proposal attempt. Invalid is a model response that
// failed validation. It is not a transport error, and it is not cached.
type Result struct {
	Proposal      Proposal
	Invalid       bool
	InvalidReason string
	CacheHit      bool
}

type proposalWire struct {
	Abstain   bool           `json:"abstain"`
	Reason    string         `json:"reason"`
	Decisions []proposedDec  `json:"decisions"`
	Links     []proposedLink `json:"links"`
}

type proposedDec struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
}

type proposedLink struct {
	Commit   string `json:"commit"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// Propose asks client for labels. A transport error is returned. An
// invalid response is a Result with Invalid set. cache may be nil.
func Propose(ctx context.Context, client judge.Client, cache *Cache, provider, model string, cas SessionCase) (Result, error) {
	cas.normalize()
	body, err := json.Marshal(cas)
	if err != nil {
		return Result{}, err
	}
	key := proposalKey(provider, model, body)
	if cache != nil {
		if p, ok := cache.Get(key); ok {
			if err := validateProposal(cas, p); err == nil {
				return Result{Proposal: p, CacheHit: true}, nil
			}
		}
	}
	if client == nil {
		return Result{}, errors.New("judge client is nil")
	}
	raw, err := client.Complete(ctx, SystemPrompt(), string(body))
	if err != nil {
		return Result{}, err
	}
	p, err := ParseProposal(raw, cas)
	if err != nil {
		return Result{Invalid: true, InvalidReason: err.Error()}, nil
	}
	if cache != nil {
		_ = cache.Put(key, provider, model, p)
	}
	return Result{Proposal: p}, nil
}

// ParseProposal validates raw model text against cas. The statement of
// each decision must appear in a turn body. A redacted case accepts
// only an abstention.
func ParseProposal(raw string, cas SessionCase) (Proposal, error) {
	text := strings.TrimSpace(raw)
	if strings.HasPrefix(text, "```") {
		text = unwrapFence(text)
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	var wire proposalWire
	if err := dec.Decode(&wire); err != nil {
		return Proposal{}, fmt.Errorf("proposal is not the JSON object")
	}
	if dec.More() {
		return Proposal{}, fmt.Errorf("proposal has trailing text")
	}
	p := Proposal{
		Abstain:   wire.Abstain,
		Reason:    strings.TrimSpace(wire.Reason),
		Decisions: []Proposed{},
		Links:     []Proposed{},
	}
	for _, d := range wire.Decisions {
		p.Decisions = append(p.Decisions, Proposed{
			ID: d.ID, Statement: d.Statement, Status: d.Status, Reason: strings.TrimSpace(d.Reason),
		})
	}
	for _, l := range wire.Links {
		p.Links = append(p.Links, Proposed{
			Commit: strings.ToLower(strings.TrimSpace(l.Commit)), Decision: l.Decision, Reason: strings.TrimSpace(l.Reason),
		})
	}
	if err := validateProposal(cas, p); err != nil {
		return Proposal{}, err
	}
	return p, nil
}

func validateProposal(cas SessionCase, p Proposal) error {
	if !oneLine(p.Reason, maxReason) {
		return errors.New("proposal reason must be one non-empty line of at most 400 characters")
	}
	if !cas.Content || p.Abstain {
		if !p.Abstain {
			return errors.New("a redacted session must abstain")
		}
		if len(p.Decisions) != 0 || len(p.Links) != 0 {
			return errors.New("an abstention has no decisions and no links")
		}
		return nil
	}
	ids := map[string]bool{}
	var bodies []string
	for _, turn := range cas.Turns {
		if turn.Body != "" {
			bodies = append(bodies, turn.Body)
		}
	}
	for _, d := range p.Decisions {
		if err := decision.ValidateRecord(decision.RecordInput{ID: d.ID, Statement: d.Statement, Status: d.Status}); err != nil {
			return err
		}
		if ids[d.ID] {
			return fmt.Errorf("duplicate decision id %s", d.ID)
		}
		ids[d.ID] = true
		if !oneLine(d.Reason, maxReason) {
			return fmt.Errorf("decision %s reason must be one non-empty line", d.ID)
		}
		if !containsBody(bodies, d.Statement) {
			return fmt.Errorf("decision %s statement is not in a turn body", d.ID)
		}
	}
	seen := map[string]bool{}
	commits := map[string]bool{}
	for _, sha := range cas.Commits {
		commits[sha] = true
	}
	for _, l := range p.Links {
		if !shaPattern.MatchString(l.Commit) || !commits[l.Commit] {
			return fmt.Errorf("link commit is not in the session")
		}
		if !ids[l.Decision] {
			return fmt.Errorf("link decision %s was not proposed", l.Decision)
		}
		if !oneLine(l.Reason, maxReason) {
			return fmt.Errorf("link %s reason must be one non-empty line", l.Commit)
		}
		key := l.Commit + " " + l.Decision
		if seen[key] {
			return fmt.Errorf("duplicate link %s", key)
		}
		seen[key] = true
	}
	return nil
}

func containsBody(bodies []string, statement string) bool {
	for _, body := range bodies {
		if strings.Contains(body, statement) {
			return true
		}
	}
	return false
}

func unwrapFence(s string) string {
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

// Cache stores validated proposals. The API key is not written.
type Cache struct {
	Dir string
}

type cacheEntry struct {
	Prompt   string   `json:"prompt"`
	Provider string   `json:"provider"`
	Model    string   `json:"model"`
	Proposal Proposal `json:"proposal"`
}

// OpenCache uses dir for proposal files. An empty dir disables it.
func OpenCache(dir string) (*Cache, error) {
	if strings.TrimSpace(dir) == "" {
		return &Cache{}, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Cache{Dir: dir}, nil
}

func proposalKey(provider, model string, caseJSON []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, PromptVersion)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, SystemPrompt())
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, provider)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, model)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(caseJSON)
	return hex.EncodeToString(h.Sum(nil))
}

func validKey(k string) bool {
	if len(k) != 64 {
		return false
	}
	for _, r := range k {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Get returns a cached proposal. ok is false on a miss or a bad file.
func (c *Cache) Get(key string) (Proposal, bool) {
	if c == nil || c.Dir == "" || !validKey(key) {
		return Proposal{}, false
	}
	body, err := os.ReadFile(filepath.Join(c.Dir, key+".json"))
	if err != nil {
		return Proposal{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var entry cacheEntry
	if err := dec.Decode(&entry); err != nil {
		return Proposal{}, false
	}
	if entry.Prompt != PromptVersion {
		return Proposal{}, false
	}
	return entry.Proposal, true
}

// Put writes a validated proposal.
func (c *Cache) Put(key, provider, model string, p Proposal) error {
	if c == nil || c.Dir == "" {
		return nil
	}
	if !validKey(key) {
		return errors.New("proposal cache key is not a hash")
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(cacheEntry{
		Prompt: PromptVersion, Provider: provider, Model: model, Proposal: p,
	}, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	tmp, err := os.CreateTemp(c.Dir, "proposal-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(c.Dir, key+".json")); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
