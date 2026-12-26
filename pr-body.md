## Summary

`sdf summary` and the session page now read back the text selective storage already keeps.

```diff
 sdf summary / session page
   tool call
     name, call id, success, duration, source
+    file_path, when stored
+    full_command, when stored
+    tool_output, when the call failed and a tail was stored
+  reasoning
+    each sdf.session.reasoning block, in stored order
```

A call with none of those stored fields keeps the metadata line. Successful tool output, read-tool output, and edit or write payloads stay hidden. A session with no reasoning rows prints no reasoning section.

## Evidence

- **Before:** `sdf summary --session grok-selective-drive-1` at `origin/main` `763a172c3bcb72ec5a6c35d53290198e7e95513d` printed metadata-only tool lines (`read_file call_id=call-read-1 success=true source=logs grok_code.tool_result`) and split the stored reasoning rows into a second `unknown` session with no reasoning text. The session page listed the same metadata-only lines.
  **After:** the same command at `10811a81da63140e2435360bd809fb71dec0e523` printed `file_path=~/notes.txt`, `file_path=~/src/main.go`, `full_command=echo SELECTIVE_PASS_CMD`, `full_command=echo SELECTIVE_FAIL_CMD; exit 7`, the failed `tool_output` ending `FAIL_OUTPUT_TAIL_MARKER`, then `DRIVE_REASONING_FIRST` and `DRIVE_REASONING_SECOND`. `--json` carried the same fields. The session page showed those values. Dropped markers `READ_FILE_OUTPUT_MARKER`, `OLD_STRING_PAYLOAD_MARKER`, `NEW_STRING_PAYLOAD_MARKER`, and `PASS_OUTPUT_MARKER` stayed off the summary, JSON, and page. A plain session kept `bash call_id=plain-1 success=true duration_ms=12 source=logs grok_code.tool_result` and printed no reasoning section.

Sealed tests: `CGO_ENABLED=0 go test ./internal/cli/ ./internal/ui/ ./internal/summary/ -count=1 -timeout 8m -run 'TestSummaryPrintsStored|TestSummaryPrintsFailed|TestSummaryPrintsStoredReasoning|TestSummaryJSONIncludes|TestSummaryKeepsMetadata|TestSummaryOmitsDropped|TestSummaryDocsName|TestSessionPageShowsStored|TestSessionPageKeepsMetadata'` exited 0.

`docs/summary.md` and `CHANGELOG.md` `[Unreleased]` name the stored tool fields and reasoning text the summary and the session page show.

Evidence folder: `artifacts/handoffs/ticket-578-evidence/` (`evidence.md`).

## Merge Danger

**Door:** two-way

The change only reads stored rows. Receiver storage is unchanged. Reverting the summary and session-page readers restores the metadata-only lines.

**Blast Radius:** summary

`sdf summary`, `--json`, and the session page start showing stored `file_path`, `full_command`, failed `tool_output`, and reasoning text. Cost, token, and outcome calculation stay as they were.

Closes #578
