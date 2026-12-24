#!/usr/bin/env python3
"""Print hand-written OTLP/JSON logs for the selective-storage drive.

usage: drive-selective-otlp.py grok-session|commits|bulk|path-secret|path-cap HOME

grok-session  one Grok session: a prompt holding a fake secret-shaped token,
              read_file, search_replace, one passing and one failing shell
              command, the final response, one api_request.
commits       a Claude Bash tool_result with git_commit_id inside
              tool_parameters (string and map), and an sdf.git.commit hook event.
bulk          80 read_file results with 24 KiB output each, the bulk an old
              --store-content store holds.
path-secret   one search_replace result whose tool_parameters.file_path is
              /tmp/<fake token>/main.go.
path-cap      two search_replace results: a 3000-byte path and a short path.

Every resource is marked sdf.fixture=sample. The token is built from pieces
so no secret-shaped literal sits in this file.
"""
import json
import sys

SESSION = "grok-selective-drive-1"
PROMPT = "Read notes.txt, edit main.go, then run the two shell commands. Use key {secret} for the API."
RESPONSE = "Read notes.txt, edited main.go, and the second command failed."
READ_OUT = "READ_FILE_OUTPUT_MARKER notes.txt body that sdf must not keep"
EDIT_OLD = "OLD_STRING_PAYLOAD_MARKER"
EDIT_NEW = "NEW_STRING_PAYLOAD_MARKER"
PASS_CMD = "echo SELECTIVE_PASS_CMD"
FAIL_CMD = "echo SELECTIVE_FAIL_CMD; exit 7"
PASS_OUT = "PASS_OUTPUT_MARKER must not be stored"
FAIL_HEAD = "FAIL_OUTPUT_HEAD_MARKER"
FAIL_TAIL = "FAIL_OUTPUT_TAIL_MARKER"
COMMIT_SHA = "a" * 40
LINKED_SHA = "c" * 40
UNLINKED_SHA = "d" * 40
HOOK_SHA = "b" * 40
T0 = 1797076800000000000


def secret():
    return "s" + "k-" + "DriveFakeToken" + "0123456789abcdef"


def value(v):
    if isinstance(v, bool):
        return {"boolValue": v}
    if isinstance(v, int):
        return {"intValue": str(v)}
    if isinstance(v, dict):
        return {"kvlistValue": {"values": [{"key": k, "value": value(x)} for k, x in v.items()]}}
    return {"stringValue": str(v)}


def attrs(d):
    return [{"key": k, "value": value(v)} for k, v in d.items()]


def logs(service, scope, events):
    records = []
    for i, (name, a) in enumerate(events):
        records.append({
            "timeUnixNano": str(T0 + i * 1_000_000),
            "eventName": name,
            "body": {"stringValue": name},
            "attributes": attrs(a),
        })
    return {"resourceLogs": [{
        "resource": {"attributes": attrs({"service.name": service, "sdf.fixture": "sample"})},
        "scopeLogs": [{"scope": {"name": scope}, "logRecords": records}],
    }]}


def ev(name, **a):
    return (name, dict({"session.id": SESSION, "event.name": name}, **a))


def grok_session(home):
    prompt = PROMPT.format(secret=secret())
    read_path = home + "/notes.txt"
    edit_path = home + "/src/main.go"
    fail_out = FAIL_HEAD + "x" * 5000 + FAIL_TAIL
    shell = dict(tool_input=None, tool_parameters=None, full_command=None)
    def sh(cmd):
        return {k: cmd for k in shell}
    events = [
        ev("grok_code.user_prompt", prompt=prompt, user_prompt=prompt, model="grok-4.7"),
        ev("grok_code.tool_decision", tool_name="read_file", tool_use_id="call-read-1", decision="allow",
           tool_input=json.dumps({"target_file": read_path}), tool_parameters=json.dumps({"file_path": read_path})),
        ev("grok_code.tool_result", tool_name="read_file", tool_use_id="call-read-1", success=True, outcome="success",
           tool_parameters={"file_path": read_path}, tool_output=READ_OUT),
        ev("grok_code.tool_result", tool_name="search_replace", tool_use_id="call-edit-1", success=True, outcome="success",
           tool_parameters={"file_path": edit_path, "old_string": EDIT_OLD, "new_string": EDIT_NEW, "content": EDIT_NEW}),
        ev("grok_code.tool_decision", tool_name="run_terminal_command", tool_use_id="call-pass-1", decision="allow", **sh(PASS_CMD)),
        ev("grok_code.tool_result", tool_name="run_terminal_command", tool_use_id="call-pass-1", success=True, outcome="success",
           tool_output=PASS_OUT, **sh(PASS_CMD)),
        ev("grok_code.tool_decision", tool_name="run_terminal_command", tool_use_id="call-fail-1", decision="allow", **sh(FAIL_CMD)),
        ev("grok_code.tool_result", tool_name="run_terminal_command", tool_use_id="call-fail-1", success=False, outcome="error",
           exit_code=7, tool_output=fail_out, **sh(FAIL_CMD)),
        ev("grok_code.assistant_response", response=RESPONSE, response_text=RESPONSE),
        ev("grok_code.api_request", model="grok-4.7", input_tokens=1200, output_tokens=80),
    ]
    return logs("grok-cli", "ai.xai.grok_code", events)


def commits(_home):
    claude = [
        ("claude_code.tool_result", {"event.name": "tool_result", "session.id": "sess-commit", "tool_name": "Bash", "success": "true",
         "tool_parameters": json.dumps({"bash_command": "git commit -m selective", "git_commit_id": COMMIT_SHA})}),
        ("claude_code.tool_result", {"event.name": "tool_result", "session.id": "sess-commit", "tool_name": "Bash", "success": "true",
         "tool_parameters": json.dumps({"bash_command": "git commit -m linked", "git_commit_id": LINKED_SHA})}),
        ("claude_code.tool_result", {"event.name": "tool_result", "session.id": "sess-commit", "tool_name": "Bash", "success": "true",
         "tool_parameters": {"bash_command": "git commit -m other", "git_commit_id": UNLINKED_SHA}}),
    ]
    out = logs("claude-code", "com.anthropic.claude_code.events", claude)
    hook = logs("sdf", "sdf.git", [("sdf.git.commit", {
        "event.name": "sdf.git.commit", "session.id": SESSION, "vcs.ref.head.revision": HOOK_SHA,
        "sdf.git.agent": "grok", "sdf.git.repo": "/tmp/repo", "sdf.git.branch": "main", "sdf.git.hook": "1"})])
    out["resourceLogs"] += hook["resourceLogs"]
    return out


def bulk(_home):
    payload = READ_OUT + "Z" * (24 * 1024)
    events = [ev("grok_code.tool_result", tool_name="read_file", tool_use_id="bulk-%d" % i, success=True,
                 outcome="success", tool_parameters={"file_path": "/tmp/notes-%d.txt" % i}, tool_output=payload)
              for i in range(80)]
    return logs("grok-cli", "ai.xai.grok_code", events)


def edit(tool_use_id, path):
    return ev("grok_code.tool_result", tool_name="search_replace", tool_use_id=tool_use_id, success=True,
              outcome="success", tool_parameters={"file_path": path, "old_string": EDIT_OLD, "new_string": EDIT_NEW})


def secret_path():
    return "/tmp/" + secret() + "/main.go"


def long_path():
    head = "/tmp/long-"
    tail = "/main.go"
    return head + "p" * (3000 - len(head) - len(tail)) + tail


SHORT_PATH = "/tmp/short/main.go"


def path_secret(_home):
    return logs("grok-cli", "ai.xai.grok_code", [edit("call-path-secret", secret_path())])


def path_cap(_home):
    return logs("grok-cli", "ai.xai.grok_code", [edit("call-path-long", long_path()), edit("call-path-short", SHORT_PATH)])


if __name__ == "__main__":
    kinds = {"grok-session": grok_session, "commits": commits, "bulk": bulk,
             "path-secret": path_secret, "path-cap": path_cap}
    if len(sys.argv) != 3 or sys.argv[1] not in kinds:
        sys.exit(__doc__)
    json.dump(kinds[sys.argv[1]](sys.argv[2]), sys.stdout)
