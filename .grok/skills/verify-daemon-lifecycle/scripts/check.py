#!/usr/bin/env python3
"""Check the sdf daemon slot model (DaemonLifecycle.tla) against the code.

  check.py                    anchors + every row of formal/checks.tsv
  check.py -v                 also print the steps of each finding
  check.py --model-as MUTANT  run the baseline and finding rows with MUTANT
                              applied: use it after you changed the code in
                              the way that MUTANT describes (see SKILL.md)
  check.py --trace SCOPE INVARIANT [MUTANT]
                              print one counterexample in sdf's words

Exit 0: every row gave its expected result. Exit 1: a row did not.
Exit 2: a code anchor is stale or the tool could not run.
"""
import argparse
import concurrent.futures
import hashlib
import os
import re
import shutil
import subprocess
import sys
import tempfile
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
SKILL = os.path.dirname(HERE)
FORMAL = os.path.join(SKILL, "formal")
sys.path.insert(0, HERE)
import anchors  # noqa: E402
import tlc_trace  # noqa: E402

# Scopes that --model-as leaves out. Concurrent holds on main in seconds
# because the lock serializes the commands; a variant that drops the lock
# makes its state space too large for a quick check.
MODEL_AS_SKIP = {"Concurrent"}

TLA_VERSION = "1.7.4"
TLA_URL = "https://github.com/tlaplus/tlaplus/releases/download/v%s/tla2tools.jar" % TLA_VERSION
TLA_SHA256 = "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"


def repo_root():
    out = subprocess.run(["git", "rev-parse", "--show-toplevel"], cwd=SKILL,
                         capture_output=True, text=True, check=True)
    return out.stdout.strip()


def tla_jar():
    jar = os.environ.get("SDF_TLA2TOOLS_JAR")
    if jar:
        return jar
    cache = os.path.join(os.environ.get("XDG_CACHE_HOME", os.path.expanduser("~/.cache")), "sdf-formal")
    jar = os.path.join(cache, "tla2tools-%s.jar" % TLA_VERSION)
    if not os.path.exists(jar):
        os.makedirs(cache, exist_ok=True)
        print("downloading tla2tools %s to %s" % (TLA_VERSION, jar))
        tmp = jar + ".part"
        urllib.request.urlretrieve(TLA_URL, tmp)
        os.replace(tmp, jar)
    with open(jar, "rb") as f:
        digest = hashlib.sha256(f.read()).hexdigest()
    if digest != TLA_SHA256:
        sys.exit("tla2tools jar %s has sha256 %s, want %s" % (jar, digest, TLA_SHA256))
    return jar


def squash(s):
    return re.sub(r"\s+", " ", s).strip()


def func_body(src, name):
    m = re.search(r"^func (\([^)]*\) )?%s\(" % re.escape(name), src, re.M)
    if not m:
        return None
    end = src.find("\nfunc ", m.end())
    return src[m.start():end if end > 0 else len(src)]


def check_anchors(root):
    stale = []
    for action, path, fn, snippets in anchors.ANCHORS:
        with open(os.path.join(root, path)) as f:
            body = func_body(f.read(), fn)
        if body is None:
            stale.append("%s: %s no longer has func %s" % (action, path, fn))
            continue
        flat, at = squash(body), 0
        for snip in snippets:
            i = flat.find(squash(snip), at)
            if i < 0:
                where = "is gone" if squash(snip) not in flat else "moved out of order"
                stale.append("%s: %s %s: %r %s" % (action, path, fn, snip, where))
                break
            at = i + len(squash(snip))
    for needle, want in anchors.CALL_SITES.items():
        got = {}
        for d in ("internal", "cmd"):
            for dirpath, _, files in os.walk(os.path.join(root, d)):
                for name in files:
                    if name.endswith(".go") and not name.endswith("_test.go"):
                        p = os.path.join(dirpath, name)
                        with open(p) as f:
                            n = f.read().count(needle)
                        if n:
                            got[os.path.relpath(p, root)] = n
        if got != want:
            stale.append("call sites of %s changed: want %s, got %s" % (needle, want, got))
    return stale


def check_digests(root):
    path = os.path.join(SKILL, "covered.sha256")
    changed = []
    with open(path) as f:
        for line in f:
            want, name = line.split()
            with open(os.path.join(root, name), "rb") as g:
                if hashlib.sha256(g.read()).hexdigest() != want:
                    changed.append(name)
    return changed


def rows():
    with open(os.path.join(FORMAL, "checks.tsv")) as f:
        for line in f:
            if line.strip() and not line.startswith("#"):
                scope, inv, mutant, expect, why = line.rstrip("\n").split("\t")
                yield scope, inv, mutant, expect, why


def run_tlc(jar, scope, inv, mutant):
    work = tempfile.mkdtemp(prefix="sdf-tlc-")
    try:
        shutil.copy(os.path.join(FORMAL, "DaemonLifecycle.tla"), work)
        with open(os.path.join(FORMAL, scope + ".cfg")) as f:
            cfg = f.read()
        cfg += 'CONSTANT Mutant = "%s"\nINVARIANT %s\n' % (mutant, inv)
        with open(os.path.join(work, "run.cfg"), "w") as f:
            f.write(cfg)
        out = subprocess.run(
            ["java", "-XX:+UseParallelGC", "-Djava.io.tmpdir=" + work, "-cp", jar, "tlc2.TLC", "-deadlock",
             "-workers", "1", "-config", "run.cfg", "-metadir", os.path.join(work, "meta"),
             "DaemonLifecycle.tla"],
            cwd=work, capture_output=True, text=True)
        text = out.stdout + out.stderr
    finally:
        shutil.rmtree(work, ignore_errors=True)
    if "Invariant %s is violated" % inv in text:
        return "violated", text
    if "No error has been found" in text:
        return "holds", text
    return "error", text


def steps(text):
    import io
    old_in, old_out = sys.stdin, sys.stdout
    sys.stdin, sys.stdout = io.StringIO(text), io.StringIO()
    try:
        tlc_trace.main()
        return sys.stdout.getvalue()
    finally:
        sys.stdin, sys.stdout = old_in, old_out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("-v", action="store_true")
    ap.add_argument("--model-as", default=None)
    ap.add_argument("--trace", nargs="+")
    args = ap.parse_args()
    if shutil.which("java") is None:
        print("java not found: install a JRE 11+ (Debian: apt-get install openjdk-21-jre-headless)")
        return 2
    jar = tla_jar()
    if args.trace:
        scope, inv = args.trace[0], args.trace[1]
        mutant = args.trace[2] if len(args.trace) > 2 else "none"
        result, text = run_tlc(jar, scope, inv, mutant)
        print("%s %s %s: %s" % (scope, inv, mutant, result))
        print(steps(text) if result == "violated" else "\n".join(text.splitlines()[-15:]))
        return 0
    root = repo_root()
    changed = check_digests(root)
    if changed:
        print("covered code changed since the sync commit: %s" % ", ".join(changed))
        print("  read those diffs against formal/DaemonLifecycle.tla before you trust a pass")
    if args.model_as is None:
        stale = check_anchors(root)
        if stale:
            print("STALE: the model no longer matches the code:")
            for s in stale:
                print("  " + s)
            print("Update DaemonLifecycle.tla (or run --model-as for a listed mutant), then anchors.py.")
            return 2
        todo = list(rows())
    else:
        todo = [(s, i, args.model_as, e, w) for s, i, m, e, w in rows()
                if m == "none" and s not in MODEL_AS_SKIP]
        print("--model-as skips scopes %s: a variant without the lock makes them too large"
              % ", ".join(sorted(MODEL_AS_SKIP)))
    with concurrent.futures.ThreadPoolExecutor(max_workers=os.cpu_count() or 2) as pool:
        results = list(pool.map(lambda r: run_tlc(jar, r[0], r[1], r[2]), todo))
    bad = 0
    for (scope, inv, mutant, expect, why), (result, text) in zip(todo, results):
        tag = "%-20s %-16s %-21s" % (scope, inv, mutant)
        if result == "error":
            bad += 1
            print("ERROR   %s TLC did not finish:\n%s" % (tag, "\n".join(text.splitlines()[-20:])))
        elif expect == "holds" and result == "holds":
            print("ok      %s holds" % tag)
        elif expect == "violated" and result == "violated":
            print("ok      %s caught (%s)" % (tag, why))
        elif expect.startswith("finding:") and result == "violated":
            print("finding %s %s still present: %s" % (tag, expect[8:], why))
            if args.v:
                print(steps(text))
        elif expect.startswith("finding:"):
            bad += 1
            print("FIXED?  %s %s no longer reproduces. Confirm the fix, then set the row to holds." % (tag, expect[8:]))
        elif expect == "violated":
            bad += 1
            print("MISSED  %s passed on broken code (%s). The check lost its teeth." % (tag, why))
        else:
            bad += 1
            print("BROKEN  %s %s is violated:" % (tag, inv))
            print(steps(text))
    print("%d rows, %d unexpected" % (len(todo), bad))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
