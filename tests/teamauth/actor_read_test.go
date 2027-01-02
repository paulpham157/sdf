//go:build !windows

package teamauth

import (
	"encoding/json"
	"strings"
	"testing"
)

func listedDecision(t *testing.T, body, id string) map[string]any {
	t.Helper()
	var g struct {
		Decisions []map[string]any `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Errorf("GET /v1/decisions is not JSON: %v: %s", err, body)
		return nil
	}
	for _, d := range g.Decisions {
		if d["id"] == id {
			return d
		}
	}
	t.Errorf("GET /v1/decisions lacks %s: %s", id, body)
	return nil
}

func hasActorID(v any, actor string) bool {
	switch v := v.(type) {
	case map[string]any:
		if v["actor_id"] == actor {
			return true
		}
		for _, child := range v {
			if hasActorID(child, actor) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if hasActorID(child, actor) {
				return true
			}
		}
	}
	return false
}

func TestActorIDIsShownOnRead(t *testing.T) {
	const writer, claimant = "writer-zed", "claimant-yuri"
	h := newHost(t)
	h.add("local-one")
	local := h.ok("decision", "list", "--json")
	if !strings.Contains(local, "local-one") {
		t.Errorf("local sdf decision list --json lacks local-one: %s", local)
	}
	if strings.Contains(local, "actor_id") {
		t.Errorf("local sdf decision list --json has actor_id: %s", local)
	}

	w, r := h.token("a", writer), h.token("a", "reader-xena")
	s := h.serve()
	body := decisionBody("remote-one")
	body["decided_by"] = claimant
	want(t, 200, "POST", s.base+"/v1/decisions", w.full, toJSON(body))

	list := want(t, 200, "GET", s.base+"/v1/decisions", r.full, "").body
	if d := listedDecision(t, list, "remote-one"); d != nil {
		if got := d["actor_id"]; got != writer {
			t.Errorf("GET /v1/decisions actor_id = %v, want %q", got, writer)
		}
		if got := d["decided_by"]; got != claimant {
			t.Errorf("GET /v1/decisions decided_by = %v, want %q", got, claimant)
		}
	}
	if d := listedDecision(t, list, "local-one"); d != nil {
		if got, ok := d["actor_id"]; ok {
			t.Errorf("GET /v1/decisions local decision has actor_id %v, want no such key", got)
		}
	}

	c := client(t, r)
	remote := func(args ...string) string {
		t.Helper()
		res := c.run(append([]string{"--server", s.base, "decision"}, args...)...)
		if res.code != 0 {
			t.Errorf("sdf --server decision %s exited %d: %s", strings.Join(args, " "), res.code, res.all())
		}
		return res.stdout
	}

	for _, tc := range []struct{ what, out string }{
		{"GET /v1/brief", want(t, 200, "GET", s.base+"/v1/brief", r.full, "").body},
		{"sdf --server decision list --json", remote("list", "--json")},
	} {
		var v any
		if err := json.Unmarshal([]byte(tc.out), &v); err != nil {
			t.Errorf("%s is not JSON: %v: %s", tc.what, err, tc.out)
			continue
		}
		if !hasActorID(v, writer) {
			t.Errorf("%s lacks actor_id %q: %s", tc.what, writer, tc.out)
		}
	}
	for _, sub := range []string{"list", "brief"} {
		if out := remote(sub); !strings.Contains(out, writer) {
			t.Errorf("sdf --server decision %s output lacks actor %q: %s", sub, writer, out)
		}
	}
}
