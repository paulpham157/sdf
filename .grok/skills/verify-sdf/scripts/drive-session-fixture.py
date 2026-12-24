#!/usr/bin/env python3
"""Write a hand-written Grok session folder for the session-reasoning drive.

usage: drive-session-fixture.py KIND DIR SESSION_ID
       drive-session-fixture.py secret

KIND
three      session.sqlite with three reasoning blocks (the second one empty)
           between non-JSON values, a user message and an ItemTable row,
           plus meta.json with sessionId.
long       one reasoning block of more than 16 KB that starts with a fake
           secret-shaped token.
utf8       one reasoning block of 16383 ASCII bytes then a euro sign and
           TAIL, so the 16384-byte cap falls inside the euro sign.
whitespace one reasoning block of only spaces, tabs and newlines, then one
           real block in a later message.
truncated  the three-block file cut to 64 bytes.
unknown    a SQLite file with only a table named other.
locked     the three-block file, then holds an exclusive lock on it until
           the process is killed. It writes DIR/locked.ready once the lock
           is held.
append     adds one reasoning block (DRIVE_REASONING_THIRD) to an existing
           session.sqlite in rollback-journal mode and closes it.
wal-hold   the three-block file switched to WAL. The process keeps a
           connection open so the WAL is not checkpointed, writes
           DIR/wal.ready, and when DIR/wal.go appears it adds the
           DRIVE_REASONING_THIRD block to the WAL only and writes DIR/wal.done.
           It runs until killed.

The shape matches a real Grok session.sqlite: tables ItemTable and
cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB), messages
under agentKv:blob:<hex>. The token is built from pieces so no
secret-shaped literal sits in this file or in the evidence.
"""
import hashlib
import json
import os
import sqlite3
import sys
import time

FIRST = "**Plan**\n\nDRIVE_REASONING_FIRST read the receiver before editing it."
SECOND = "**Check**\n\nDRIVE_REASONING_SECOND the test covers the empty block."
THIRD = "**Append**\n\nDRIVE_REASONING_THIRD written while sdf serve runs."
ASSISTANT_TEXT = "DRIVE_ASSISTANT_TEXT is a text block, not reasoning"
USER_TEXT = "DRIVE_USER_TEXT is the user's message"
CAP = 16 << 10


def secret():
    return "s" + "k-" + "DriveReasoningToken" + "0123456789abcd"


def message(role, blocks):
    return json.dumps({"role": role, "id": "1", "content": blocks, "providerOptions": {}}).encode()


def reasoning(text):
    return {"type": "reasoning", "text": text, "providerOptions": {}}


def three_values():
    return [
        b"\x00\x01not-json-blob",
        message("user", [{"type": "text", "text": USER_TEXT}]),
        message("assistant", [reasoning(FIRST), {"type": "text", "text": ASSISTANT_TEXT}]),
        b"plain text that is not JSON",
        message("assistant", [reasoning("")]),
        message("assistant", [reasoning(SECOND), {"type": "tool_use", "name": "read_file", "input": {}}]),
    ]


def long_values():
    return [message("assistant", [reasoning(secret() + " " + "r" * (CAP + 64))])]


def utf8_values():
    return [message("assistant", [reasoning("a" * (CAP - 1) + "\u20acTAIL")])]


def whitespace_values():
    return [
        message("assistant", [reasoning("   \n\t  ")]),
        message("assistant", [reasoning(FIRST)]),
    ]


def write_sqlite(path, values):
    if os.path.exists(path):
        os.remove(path)
    db = sqlite3.connect(path)
    db.execute("CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)")
    db.execute("CREATE TABLE cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)")
    db.execute("INSERT INTO ItemTable(key, value) VALUES (?, ?)", ("agentKv:meta", b'{"version":1}'))
    for i, v in enumerate(values):
        key = "agentKv:blob:" + hashlib.sha256(v + bytes([i])).hexdigest()
        db.execute("INSERT INTO cursorDiskKV(key, value) VALUES (?, ?)", (key, v))
    db.commit()
    db.close()


def write_meta(d, session_id):
    with open(os.path.join(d, "meta.json"), "w") as f:
        json.dump({"schemaVersion": 1, "sessionId": session_id}, f)


def main():
    if sys.argv[1:] == ["secret"]:
        print(secret())
        return
    if len(sys.argv) != 4:
        sys.exit(__doc__)
    kind, d, session_id = sys.argv[1:]
    os.makedirs(d, exist_ok=True)
    write_meta(d, session_id)
    path = os.path.join(d, "session.sqlite")
    if kind == "three":
        write_sqlite(path, three_values())
    elif kind == "long":
        write_sqlite(path, long_values())
    elif kind == "utf8":
        write_sqlite(path, utf8_values())
    elif kind == "whitespace":
        write_sqlite(path, whitespace_values())
    elif kind == "truncated":
        write_sqlite(path, three_values())
        os.truncate(path, 64)
    elif kind == "unknown":
        if os.path.exists(path):
            os.remove(path)
        db = sqlite3.connect(path)
        db.execute("CREATE TABLE other (id INTEGER)")
        db.commit()
        db.close()
    elif kind == "locked":
        write_sqlite(path, three_values())
        db = sqlite3.connect(path, isolation_level=None)
        db.execute("PRAGMA locking_mode=EXCLUSIVE")
        db.execute("BEGIN EXCLUSIVE")
        open(os.path.join(d, "locked.ready"), "w").close()
        while True:
            time.sleep(1)
    elif kind == "append":
        v = message("assistant", [reasoning(THIRD)])
        db = sqlite3.connect(path)
        db.execute("INSERT INTO cursorDiskKV(key, value) VALUES (?, ?)",
                   ("agentKv:blob:" + hashlib.sha256(v + b"append").hexdigest(), v))
        db.commit()
        db.close()
    elif kind == "wal-hold":
        write_sqlite(path, three_values())
        db = sqlite3.connect(path, isolation_level=None)
        db.execute("PRAGMA journal_mode=WAL")
        db.execute("PRAGMA wal_autocheckpoint=0")
        db.execute("INSERT INTO ItemTable(key, value) VALUES (?, ?)", ("agentKv:wal", b"{}"))
        open(os.path.join(d, "wal.ready"), "w").close()
        while not os.path.exists(os.path.join(d, "wal.go")):
            time.sleep(0.1)
        v = message("assistant", [reasoning(THIRD)])
        db.execute("INSERT INTO cursorDiskKV(key, value) VALUES (?, ?)",
                   ("agentKv:blob:" + hashlib.sha256(v + b"wal").hexdigest(), v))
        open(os.path.join(d, "wal.done"), "w").close()
        while True:
            time.sleep(1)
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
