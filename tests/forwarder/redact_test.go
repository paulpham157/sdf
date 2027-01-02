//go:build !windows

package forwarder

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

type secret struct{ kind, text, core string }

func secrets(t *testing.T) []secret {
	mk := func(kind, pre, post string) secret {
		c := "9" + randHex(16)
		return secret{kind, pre + c + post, c}
	}
	b64 := base64.RawURLEncoding.EncodeToString
	sig := b64(randBytes(24))
	pemCore := base64.StdEncoding.EncodeToString(randBytes(48))
	label := "PRIVATE" + " KEY-----"
	tok := fakeToken(t, "u")
	return []secret{
		mk("provider key", "gh"+"p_", ""),
		mk("api key", "s"+"k-proj-", ""),
		{"jwt", b64([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + b64([]byte(`{"sub":"`+randHex(6)+`"}`)) + "." + sig, sig},
		{"pem", "-----BEGIN " + label + "\n" + pemCore + "\n-----END " + label, pemCore},
		mk("bearer", "Bearer ", ""),
		mk("url userinfo", "https://user:", "@example.com/x"),
		mk("url query", "https://example.com/x?token=", ""),
		{"sdf token", tok, secretOf(tok)},
	}
}

// everywhere puts value(place) in every string field that may survive.
func everywhere(marker string, value func(place string) string) map[string]proto.Message {
	id := func() *commonpb.KeyValue { return kv("session.id", marker) }
	res := func(sig string) *resourcepb.Resource { return resource(kv("host.label", value(sig+" resource"))) }
	scope := func(sig string) *commonpb.InstrumentationScope {
		return &commonpb.InstrumentationScope{Name: "scope", Attributes: attrs{kv("scope.label", value(sig+" scope"))}}
	}
	nested := func(sig string) *commonpb.KeyValue {
		return &commonpb.KeyValue{Key: "nested", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: attrs{
			{Key: "list", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{sv(value(sig + " nested"))}}}}},
		}}}}}
	}
	sp := span(value("span name"), id(), kv("span.label", value("span")), kv("user_prompt", value("span prompt")), nested("span"))
	sp.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: value("status")}
	sp.Events = []*tracepb.Span_Event{{TimeUnixNano: now(), Name: "event", Attributes: attrs{kv("event.label", value("span event"))}}}
	sp.Links = []*tracepb.Span_Link{{TraceId: randBytes(16), SpanId: randBytes(8), Attributes: attrs{kv("link.label", value("span link"))}}}
	return map[string]proto.Message{
		"traces":  tracesOf(res("traces"), scope("traces"), sp),
		"metrics": metricsOf(res("metrics"), scope("metrics"), point(id(), kv("point.label", value("metric point")), nested("metric"))),
		"logs":    logsOf(res("logs"), scope("logs"), logRec("claude_code.user_prompt", id(), kv("log.label", value("log")), kv("prompt", value("prompt")), nested("log"))),
	}
}

// capture returns what the spool held and what the server then received.
func capture(t *testing.T, marker string, msgs map[string]proto.Message, ctype string) (spool, wire string, delivered []got) {
	t.Helper()
	s := paused(t)
	h := newClient(t, s.url, "")
	f := h.forward()
	for _, sig := range signals {
		m, ok := msgs[sig]
		if !ok {
			continue
		}
		body := marshal(t, m)
		if ctype == jsonType {
			body = marshalJSON(t, m)
		}
		if r := send(t, f.base+"/v1/"+sig, ctype, body); r.code != 200 {
			t.Fatalf("POST /v1/%s = %d: %s", sig, r.code, r.body)
		}
	}
	spool = h.spoolHolds(t, marker)
	f.stop()
	s.always(200)
	h.forward()
	delivered = s.wait(t, len(msgs))
	return spool, s.everything(), delivered
}

func TestForwardRemovesSecrets(t *testing.T) {
	t.Parallel()
	for _, ctype := range []string{protoType, jsonType} {
		t.Run(ctype, func(t *testing.T) {
			t.Parallel()
			planted := map[string]secret{}
			m := word("sec")
			msgs := everywhere(m, func(place string) string {
				var parts []string
				for _, s := range secrets(t) {
					planted[place+" / "+s.kind] = s
					parts = append(parts, s.text)
				}
				return "see " + strings.Join(parts, " ; ") + " end"
			})
			spool, wire, _ := capture(t, m, msgs, ctype)
			for where, s := range planted {
				if strings.Contains(wire, s.core) {
					t.Errorf("%s reached the server", where)
				}
				if strings.Contains(spool, s.core) {
					t.Errorf("%s reached the spool", where)
				}
			}
		})
	}
}

func TestHookEmitRemovesUserToken(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")
	for _, kind := range []string{"u", "q", "r", "a"} {
		tok := fakeToken(t, kind)
		m := word("hook")
		body := fmt.Sprintf(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"sdf-git-hook"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"%d","body":{"stringValue":"sdf.git.commit"},"attributes":[{"key":"event.name","value":{"stringValue":"sdf.git.commit"}},{"key":"session.id","value":{"stringValue":%q}},{"key":"sdf.git.branch","value":{"stringValue":"fix %s"}}]}]}]}]}`, now(), m, tok)
		r := h.runIn(body, "hook", "emit", "git-commit", "--url", s.url+"/v1/logs")
		if r.code != 0 {
			t.Fatalf("hook emit exited %d: %s", r.code, r.all())
		}
		if s.waitFor(t, m).has(secretOf(tok)) {
			t.Errorf("sdf hook emit sent a kind %s token", kind)
		}
	}
}

func bytesAttr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte(v)}}}
}

func unknown(m proto.Message, v string) {
	b := protowire.AppendTag(nil, 9999, protowire.BytesType)
	m.ProtoReflect().SetUnknown(protowire.AppendString(b, v))
}

func TestForwardDropsUnkeptContent(t *testing.T) {
	t.Parallel()
	for _, withSecret := range []bool{false, true} {
		for _, ctype := range []string{protoType, jsonType} {
			t.Run(fmt.Sprintf("secret=%v %s", withSecret, ctype), func(t *testing.T) {
				t.Parallel()
				dropped := map[string]string{}
				d := func(name string) string {
					dropped[name] = word("drop")
					return dropped[name]
				}
				m := word("cap")
				kept := word("kept")
				prompt := "please keep " + kept
				if withSecret {
					prompt += " " + secrets(t)[0].text
				}
				res := resource(kv("tool_output", d("resource content")), bytesAttr("blob", d("resource bytes")))
				rec := logRec("claude_code.tool_result", kv("session.id", m), kv("tool_name", "Bash"), kv("tool_use_id", "t1"),
					kv("success", "true"), kv("tool_output", d("successful tool output")), kv("stdout", d("stdout")),
					kv("tool_parameters", `{"other":"`+d("tool parameters")+`"}`), bytesAttr("blob", d("log bytes")))
				free := logRec("claude_code.user_prompt", kv("session.id", m), kv("prompt", prompt))
				free.Body = sv("free text " + d("log body"))
				logs := logsOf(res, nil, rec, free)
				sp := span("claude_code.tool", kv("session.id", m), kv("gen_ai.tool.call.result", d("span tool result")), bytesAttr("blob", d("span bytes")))
				sp.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK, Message: d("ok status")}
				traces := tracesOf(resource(), nil, sp)
				pt := point(kv("session.id", m), kv("output", d("metric content")), bytesAttr("blob", d("metric bytes")))
				metrics := metricsOf(resource(), nil, pt)
				if ctype == protoType {
					for name, msg := range map[string]proto.Message{"logs root": logs, "resource": res, "log": rec, "span": sp, "point": pt, "attr": rec.Attributes[1].Value} {
						unknown(msg, d("unknown field in "+name))
					}
				}
				spool, wire, _ := capture(t, m, map[string]proto.Message{"logs": logs, "traces": traces, "metrics": metrics}, ctype)
				if !strings.Contains(wire, kept) {
					t.Error("the kept prompt did not reach the server")
				}
				for name, v := range dropped {
					enc := base64.StdEncoding.EncodeToString([]byte(v))
					for where, text := range map[string]string{"server": wire, "spool": spool} {
						if strings.Contains(text, v) || strings.Contains(text, enc) {
							t.Errorf("%s reached the %s", name, where)
						}
					}
				}
			})
		}
	}
}

func homeBatch(home, marker string, rels *[]string) map[string]proto.Message {
	return everywhere(marker, func(place string) string {
		rel := "proj/" + strings.ReplaceAll(place, " ", "-")
		*rels = append(*rels, rel)
		return filepath.Join(home, rel)
	})
}

func TestForwardKeepsHomeForLoopback(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")
	f := h.forward()
	var rels []string
	msgs := homeBatch(h.home, word("home"), &rels)
	for _, sig := range signals {
		post(t, f.base, sig, msgs[sig])
	}
	s.wait(t, 3)
	for _, rel := range []string{"proj/log", "proj/span", "proj/metric-point", "proj/logs-resource", "proj/prompt"} {
		if !s.seen(filepath.Join(h.home, rel)) {
			t.Errorf("loopback server did not get the full path of %s", rel)
		}
	}
}

func checkHomeRewritten(t *testing.T, home, text string) {
	t.Helper()
	if strings.Contains(text, home) {
		t.Error("an off-machine batch still holds the home path")
	}
	for _, rel := range []string{"proj/log", "proj/span", "proj/metric-point", "proj/logs-resource", "proj/prompt"} {
		if !strings.Contains(text, "~/"+rel) {
			t.Errorf("off-machine batch lacks ~/%s", rel)
		}
	}
}

// TestForwardRewritesHomeInSpool needs no reachable remote server.
func TestForwardRewritesHomeInSpool(t *testing.T) {
	t.Parallel()
	h := newClient(t, "https://192.0.2.10:4318", "")
	f := h.forward()
	var rels []string
	m := word("home")
	msgs := homeBatch(h.home, m, &rels)
	for _, sig := range signals {
		post(t, f.base, sig, msgs[sig])
	}
	checkHomeRewritten(t, h.home, h.spoolHolds(t, m))
}

func text(v *commonpb.AnyValue) string {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case nil:
		return ""
	}
	return v.String()
}

var ruleID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// ruleCounts reads sdf.redactor.counts in any of its plausible encodings.
func ruleCounts(t *testing.T, v *commonpb.AnyValue) int {
	t.Helper()
	total := 0
	add := func(id string, n int) {
		if !ruleID.MatchString(id) {
			t.Errorf("counts key %q is not a rule id", id)
		}
		total += n
	}
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_KvlistValue:
		for _, e := range x.KvlistValue.GetValues() {
			n, err := strconv.Atoi(text(e.Value))
			if err != nil {
				t.Errorf("count for %q is not a number", e.Key)
			}
			add(e.Key, n)
		}
	case *commonpb.AnyValue_StringValue:
		s := strings.TrimSpace(x.StringValue)
		if s == "" {
			return 0
		}
		var m map[string]int
		if json.Unmarshal([]byte(s), &m) == nil {
			for id, n := range m {
				add(id, n)
			}
			return total
		}
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
			i := strings.LastIndexAny(part, "=:")
			if i < 0 {
				t.Errorf("counts %q is not rule ids and counts", s)
				return 0
			}
			n, err := strconv.Atoi(part[i+1:])
			if err != nil {
				t.Errorf("counts %q is not rule ids and counts", s)
			}
			add(part[:i], n)
		}
	case *commonpb.AnyValue_ArrayValue:
		if len(x.ArrayValue.GetValues()) > 0 {
			return -1
		}
	case nil:
	default:
		t.Errorf("counts has unexpected shape %v", v)
	}
	return total
}

func TestForwardRedactorEnvelope(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	f := newClient(t, s.url, "").forward()
	keys := []string{"sdf.redactor.version", "sdf.redactor.ruleset_sha256", "sdf.redactor.policy", "sdf.redactor.counts"}
	forged := word("forged")
	sec := secrets(t)[4]
	for _, sig := range signals {
		for _, mode := range []string{"clean", "secret", "forged"} {
			m := word("env")
			label := "plain"
			if mode != "clean" {
				label = "use " + sec.text
			}
			msg := batch(sig, m)
			extra := attrs{kv("label", label)}
			if mode == "forged" {
				for _, k := range keys {
					extra = append(extra, kv(k, forged))
				}
			}
			var r *resourcepb.Resource
			switch x := msg.(type) {
			case *tracepb.TracesData:
				r = x.ResourceSpans[0].Resource
			case *metricspb.MetricsData:
				r = x.ResourceMetrics[0].Resource
			case *logspb.LogsData:
				r = x.ResourceLogs[0].Resource
			}
			r.Attributes = append(r.Attributes, extra...)
			post(t, f.base, sig, msg)
			for _, res := range resources(decode(t, s.waitFor(t, m))) {
				vals := map[string]*commonpb.AnyValue{}
				for _, k := range keys {
					v := find(res, k)
					if len(v) != 1 {
						t.Errorf("%s %s: %d values of %s, want 1", sig, mode, len(v), k)
						continue
					}
					if strings.Contains(v[0].String(), forged) || strings.Contains(v[0].String(), sec.core) {
						t.Errorf("%s %s: %s holds client content", sig, mode, k)
					}
					vals[k] = v[0]
				}
				if len(vals) != len(keys) {
					continue
				}
				for _, k := range []string{keys[0], keys[2]} {
					if text(vals[k]) == "" {
						t.Errorf("%s is empty", k)
					}
				}
				if sum := text(vals[keys[1]]); !regexp.MustCompile(`[0-9a-fA-F]{64}`).MatchString(sum) {
					t.Errorf("ruleset_sha256 = %q", sum)
				}
				if n := ruleCounts(t, vals[keys[3]]); mode != "clean" && n == 0 {
					t.Errorf("%s %s: counts is empty after a secret was removed", sig, mode)
				}
			}
		}
	}
}
