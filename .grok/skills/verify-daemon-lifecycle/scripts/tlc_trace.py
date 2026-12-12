#!/usr/bin/env python3
"""Turn a TLC counterexample for DaemonLifecycle.tla into steps in sdf's words.

Reads TLC output on stdin. Prints one line per step, naming the command, the
code line, and what happened to ~/.sdf/sdf.pid and the daemons.
"""
import re
import sys

WHO = {"s": "sdf start", "t": "sdf stop", "r": "sdf restart"}

STEP = {
    "Begin": "runs",
    "SRead": "reads sdf.pid (daemon.go:299 via :51)",
    "SClassify": "classifies the pid (daemon.go:56-66)",
    "SRmStale": "removes sdf.pid as stale (daemon.go:65)",
    "CLink": "claimPIDFile: os.Link (daemon_unix.go:145)",
    "CRead": "claimPIDFile: reads sdf.pid (daemon_unix.go:153)",
    "CCheck": "claimPIDFile: is that pid alive? (daemon_unix.go:161)",
    "CRm": "claimPIDFile: removes sdf.pid (daemon_unix.go:164)",
    "Spawn": "spawns sdf __daemon (daemon_unix.go:220)",
    "PWrite": "writes the child's pid (daemon_unix.go:225)",
    "Wait": "waits 1.5 s for the child (daemon_unix.go:229-235)",
    "FailRm": "child died: removes sdf.pid (daemon.go:80)",
    "TRead": "reads sdf.pid (daemon.go:299 via :111)",
    "TClassify": "classifies the pid (daemon.go:116-128)",
    "TRmStale": "removes sdf.pid as stale (daemon.go:121)",
    "TSignal": "stopDaemon: SIGTERM (daemon_unix.go:172-182)",
    "TWait": "stopDaemon: waits until the pid is gone (daemon_unix.go:185-199)",
    "TRm": "removes sdf.pid (daemon.go:133)",
    "RRead": "reads sdf.pid (daemon.go:299 via :221)",
    "RClassify": "classifies the pid (daemon.go:226-255)",
    "RSignal": "stopDaemon: SIGTERM (daemon.go:245)",
    "RWait": "stopDaemon: waits until the pid is gone (daemon_unix.go:185-199)",
    "RRm": "removes sdf.pid (daemon.go:249)",
    "RRmStale": "removes sdf.pid as stale (daemon.go:254)",
    "Exit": "exits",
    "ChildWrite": "writes its own pid (daemon_unix.go:297)",
    "DaemonExit": "exits",
}


def who(cmd):
    return "%s %s" % (WHO.get(cmd[0], cmd), cmd)


def parse(text):
    states = []
    for block in re.split(r"\n(?=State \d+: )", text):
        m = re.match(r"State (\d+): <(\w+)", block)
        if not m:
            continue
        vals = {}
        for line in block.splitlines()[1:]:
            mm = re.match(r"/\\ (\w+) = (.*)", line.strip())
            if mm:
                vals[mm.group(1)] = mm.group(2)
        states.append((m.group(2), vals))
    return states


def fmap(s):
    return dict(re.findall(r'(\w+) \|-> "?([\w]+)"?', s or ""))


def fset(s):
    return set(re.findall(r'"([\w]+)"', s or ""))


def pid(s):
    s = (s or "").strip('"')
    return "absent" if s == "none" else s


def main():
    text = sys.stdin.read()
    m = re.search(r"Invariant (\w+) is violated", text)
    if not m:
        print("no counterexample in TLC output")
        return 1
    states = parse(text)
    if not states:
        print("no states in TLC output")
        return 1
    _, first = states[0]
    print("  start: sdf.pid=%s, live daemons=%s" % (
        pid(first.get("pidfile")),
        sorted(p for p in fset(first.get("alive")) if p.startswith("d")) or "none"))
    prev = first
    for n, (action, cur) in enumerate(states[1:], 1):
        pc0, pc1 = fmap(prev.get("pc")), fmap(cur.get("pc"))
        ch0, ch1 = fmap(prev.get("child")), fmap(cur.get("child"))
        al0, al1 = fset(prev.get("alive")), fset(cur.get("alive"))
        actor = next((c for c in pc1 if pc1[c] != pc0.get(c)), None)
        if action == "ChildWrite":
            c = next((c for c in ch1 if ch1[c] != ch0.get(c)), "?")
            actor_txt = "daemon d_%s" % c
        elif action == "DaemonExit":
            gone = sorted(al0 - al1)
            actor_txt = "daemon %s" % (gone[0] if gone else "?")
        else:
            actor_txt = who(actor) if actor else action
        note = []
        if prev.get("pidfile") != cur.get("pidfile"):
            note.append("sdf.pid %s -> %s" % (pid(prev.get("pidfile")), pid(cur.get("pidfile"))))
        if action in ("SRead", "TRead", "RRead", "CRead") and actor:
            note.append("sees %s" % pid(fmap(cur.get("seen")).get(actor)))
        if action in ("SRead", "TRead", "RRead", "CRead", "SClassify", "TClassify",
                      "RClassify", "CCheck") and actor and not pc1.get(actor, "").endswith(("classify", "check")):
            note.append("next: %s" % pc1.get(actor))
        born = sorted(p for p in al1 - al0 if p.startswith("d"))
        if born:
            note.append("daemon %s alive" % born[0])
        print("  %2d. %s %s%s" % (n, actor_txt, STEP.get(action, action),
                                  (" [" + "; ".join(note) + "]") if note else ""))
        prev = cur
    live = sorted(p for p in fset(prev.get("alive")) if p.startswith("d"))
    print("  end: sdf.pid=%s, live daemons=%s -> %s violated" % (
        pid(prev.get("pidfile")), live or "none", m.group(1)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
