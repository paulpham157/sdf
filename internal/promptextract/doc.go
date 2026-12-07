// Package promptextract pulls user-typed prompt text out of a Claude Code
// session JSONL stream, a Grok Build 2.x agent-host transcript, or a
// Grok Build 1.x chat_history.jsonl stream.
//
// The package is experimental. It is intentionally unwired from sdf serve,
// the CLI, and the SQLite store. Wiring still waits on an ADR under
// docs/adr/, on the Claude edge cases that are still open, and on the
// default that prompt text is stored only with an opt-in such as
// --store-content. A well-formed Claude Code 2.1.332 pass (Linux,
// non-interactive, 2026-11-27) is recorded in
// dev-docs/research/user-prompt-extraction.md and in this package's
// testdata. A Grok Build 2.0.13 agent-host transcript pass (Linux,
// 2026-12-07) is recorded in the same testdata. The 1.x chat_history.jsonl
// path is unverified: there was no live 1.x file on the author's box, so
// the parser follows the 1.0.92 live note in that research document and
// was not re-verified. 2.x system and tool-result shapes were taken from
// session.sqlite of the same 2.0.13 runtime, not from a live jsonl, and
// are also unverified as transcript lines. It does not read the other
// six agents. Nothing in this module imports it. Extract reads an
// io.Reader. ExtractFile opens the path it is given and treats a missing
// file as an empty success; it does not search ~/.claude or ~/.grok.
// On a Grok 2.x prompt, Prompt.Timestamp is the free-text inner
// <timestamp> string (for example "Monday, Dec 7, 2026, 4:43 PM (UTC+7)"),
// not the RFC3339 value Claude Code records.
//
// What the filter keeps and drops, on the rules in
// dev-docs/research/user-prompt-extraction.md:
//
//   - Claude Code: drop a record whose type is not the JSON string
//     "user"; drop a user record with isMeta, isSidechain, or
//     isCompactSummary set to JSON true; drop tool_result blocks.
//   - Grok Build 2.x: there is no top-level type field. Keep a record
//     whose role is the JSON string "user" and whose text contains a
//     <user_query> region. Drop assistant, system, and tool roles,
//     including when their text quotes <user_query>, and drop user
//     lines with no <user_query> (for example a <user_info> prefix).
//     System and tool-result shapes were not seen in a live jsonl and
//     are unverified as transcript lines.
//   - Grok Build 1.x chat_history.jsonl (unverified against a live
//     file): keep a type "user" record that has a prompt_index or a
//     <user_query>. Drop synthetic_reason values other than "human",
//     and drop user lines with neither prompt_index nor <user_query>.
//     The extractor also accepts a <user_query> with no prompt_index
//     as a defensive fallback; that was not seen in the 1.0.92
//     capture.
//
// Across those paths the filter also drops balanced <system-reminder>
// regions (ASCII case-insensitive, attributes allowed on the opener);
// balanced <command-name>, <command-message>, <command-args>,
// <local-command-stdout>, <local-command-stderr>, <local-command-caveat>,
// <bash-input>, <bash-stdout>, and <bash-stderr> regions; and text that is
// exactly "[Request interrupted by user]" or "[Request interrupted by user
// for tool use]". An unclosed <system-reminder> is left in place, so text
// after it is kept. Whether a live file marks skills or internal commands
// with isMeta is needs verification. This package does not treat that as
// a fact.
//
// Extract returns raw, unredacted text. A prompt can contain pasted
// credentials or other PII. Extract does not strip control characters,
// ANSI escapes, NUL, or bidi overrides. A terminal or UI that prints the
// text has to sanitize it. Any future persistence has to be opt-in, the
// same kind of choice as --store-content, and any key that stores the
// prompt has to be added to the content-key list in internal/record/redact.go
// so the default redaction still drops it. Extracted prompt text must
// never feed decision inference.
//
// MaxLineBytes caps the raw length of one input line. Peak memory for a
// line of that size is about 3-5x higher because of JSON decoding. The
// stream caps (MaxInputBytes, MaxPrompts, MaxOutputBytes, MaxErrors) fail
// closed with an empty Result.
package promptextract
