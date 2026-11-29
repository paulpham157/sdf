// Package live measures decision and link recall by driving the real
// agent CLIs SDF records. It is opt-in. A run with no API key does not
// call the network, and go test does not call a provider.
//
// --judge labels paraphrase matches the exact matcher missed and
// classifies reject and many-to-many. Those scores are a second block.
// --compare diffs two JSON reports, including harness reports from
// --harness. --export-sessions, --propose-sessions, and --score-review
// label real sessions. None of those paths run unless asked, and the
// tests do not call a provider.
//
// Each supported CLI is configured to export OTLP to a temporary sdf
// serve, to load the shipped sdf-decisions skill, and to call a model
// through a localhost proxy. The proxy forwards to an OpenAI-compatible
// base (Chat Completions and Responses) or an Anthropic Messages base,
// retries HTTP 429 and 5xx, and holds the API key. CLIs receive a per-run
// local token, not that key. The proxy checks the token and then adds the
// provider key on the upstream request.
//
// Gemini CLI is unsupported with this provider: it speaks Gemini
// generateContent, and TokenRouter has no working generateContent
// endpoint. Codex is unsupported too: TokenRouter returns HTTP 400 when a
// Responses request includes tool_choice or reasoning, and Codex has no
// setting that omits those fields. The runner reports those reasons and
// does not invent a session.
package live
