#!/usr/bin/env python3
"""Write one hand-written Claude Code transcript for drive-claude-thinking.sh.

The fake secret is joined from pieces at run time. Callers must not copy it
into evidence files.
"""
import json
import os
import sys

SESSION = "session-claude-think-a"
SIGNATURE = "claude-thinking-signature-must-not-be-stored"
PROMPT = "CLAUDE_THINK_PROMPT_MUST_NOT_BE_STORED"
ASSISTANT = "CLAUDE_THINK_ASSISTANT_TEXT_MUST_NOT_BE_STORED"
TOOL_OUT = "CLAUDE_THINK_TOOL_OUTPUT_MUST_NOT_BE_STORED"
WRITE_PATH = "claude-think-write.go"
FIRST = "first claude thinking block"
SECOND = "second claude thinking block"
HIST_A = "historical claude thinking block a"
HIST_B = "historical claude thinking block b"
LIVE = "live claude thinking block after bookmark"
CAP = 16 << 10


def secret():
    return "sk-" + "ClaudeThinkFakeToken0123456789abcd"


def thinking_line(session, ts, thinking, signature=SIGNATURE):
    rec = {
        "type": "assistant",
        "timestamp": ts,
        "sessionId": session,
        "message": {
            "role": "assistant",
            "content": [
                {"type": "thinking", "thinking": thinking, "signature": signature},
                {"type": "text", "text": ASSISTANT},
            ],
        },
    }
    return json.dumps(rec, separators=(",", ":"))


def user_line(session):
    return json.dumps(
        {
            "type": "user",
            "sessionId": session,
            "timestamp": "2026-12-12T14:58:00Z",
            "message": {"role": "user", "content": PROMPT},
        },
        separators=(",", ":"),
    )


def write_line(session):
    return json.dumps(
        {
            "type": "assistant",
            "sessionId": session,
            "timestamp": "2026-12-12T14:59:03Z",
            "message": {
                "role": "assistant",
                "content": [
                    {"type": "text", "text": ASSISTANT},
                    {
                        "type": "tool_use",
                        "name": "Write",
                        "input": {"file_path": WRITE_PATH, "content": ASSISTANT},
                    },
                ],
            },
        },
        separators=(",", ":"),
    )


def tool_result_line(session):
    return json.dumps(
        {
            "type": "user",
            "sessionId": session,
            "timestamp": "2026-12-12T14:59:04Z",
            "message": {
                "role": "user",
                "content": [{"type": "tool_result", "content": TOOL_OUT}],
            },
        },
        separators=(",", ":"),
    )


def three_block(session):
    return "\n".join(
        [
            user_line(session),
            thinking_line(session, "2026-12-12T14:59:00Z", FIRST),
            thinking_line(session, "2026-12-12T14:59:01Z", ""),
            thinking_line(session, "2026-12-12T14:59:02Z", SECOND),
            write_line(session),
            tool_result_line(session),
        ]
    ) + "\n"


def history(session):
    return "\n".join(
        [
            user_line(session),
            thinking_line(session, "2026-12-12T14:59:00Z", HIST_A),
            thinking_line(session, "2026-12-12T14:59:01Z", ""),
            thinking_line(session, "2026-12-12T14:59:02Z", HIST_B),
            write_line(session),
            tool_result_line(session),
        ]
    ) + "\n"


def cap_line(session):
    redacted_prefix = "<REDACTED> "
    long = secret() + " " + ("a" * (CAP - 1 - len(redacted_prefix))) + "€TAIL"
    return thinking_line(session, "2026-12-12T14:59:00Z", long) + "\n"


def one_line(session, text):
    return thinking_line(session, "2026-12-12T14:59:00Z", text) + "\n"


def live_line(session):
    return thinking_line(session, "2026-12-12T15:00:00Z", LIVE) + "\n"


def write(path, body):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(body)


def main():
    if len(sys.argv) < 3:
        print(
            "usage: drive-claude-thinking-fixture.py KIND PATH [SESSION]",
            file=sys.stderr,
        )
        return 2
    kind, path = sys.argv[1], sys.argv[2]
    session = sys.argv[3] if len(sys.argv) > 3 else SESSION
    if kind == "three":
        write(path, three_block(session))
    elif kind == "history":
        write(path, history(session))
    elif kind == "cap":
        write(path, cap_line(session))
    elif kind == "one":
        write(path, one_line(session, FIRST))
    elif kind == "append-live":
        with open(path, "a", encoding="utf-8") as f:
            f.write(live_line(session))
    elif kind == "secret":
        sys.stdout.write(secret())
    else:
        print("unknown kind: " + kind, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main())
