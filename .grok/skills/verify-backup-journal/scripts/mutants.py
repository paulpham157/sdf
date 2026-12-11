#!/usr/bin/env python3
"""Show that the backup journal check can fail.

Each mutant breaks one line of internal/backup the way a careless edit
would. The check must then fail and name a broken promise. The working tree
is never edited: the mutated file is handed to `go test` through -overlay.

Run from the repository root:
    .grok/skills/verify-backup-journal/scripts/mutants.py

Exit 0 means every mutant was caught. A mutant whose `old` text is no longer
in the file means the code moved on: read the change, then update the mutant.
"""
import json
import os
import subprocess
import sys
import tempfile

PKG = "internal/backup"
TAGS = ("BACKUP-FIRST", "REFUSE-ON-DRIFT", "ALL-OR-NOTHING", "STAYS-REVERSIBLE", "NOTHING-LOST", "TWO-COMMANDS")

MUTANTS = [
    {
        "name": "no copy is taken before a change",
        "file": "run.go",
        "catches": "BACKUP-FIRST",
        "edits": [(
            "\t\tif err := writePrivate(r.copyPath(e.Copy), body); err != nil {\n\t\t\treturn -1, \"\", err\n\t\t}\n",
            "",
        )],
    },
    {
        "name": "the change is applied before it is recorded",
        "file": "run.go",
        "catches": "STAYS-REVERSIBLE",
        "edits": [(
            "\tif err := r.persist(); err != nil {\n"
            "\t\tr.takeBack(prevFiles, prevDirs, copied)\n"
            "\t\treturn backupErr(path, err)\n"
            "\t}\n"
            "\tif err := apply(); err != nil {\n"
            "\t\t_ = removeEmptyDirs(dirs)\n"
            "\t\tr.takeBack(prevFiles, prevDirs, copied)\n"
            "\t\treturn fmt.Errorf(\"%s: %w; it was not changed\", path, err)\n"
            "\t}\n",
            "\tif err := apply(); err != nil {\n"
            "\t\t_ = removeEmptyDirs(dirs)\n"
            "\t\tr.takeBack(prevFiles, prevDirs, copied)\n"
            "\t\treturn fmt.Errorf(\"%s: %w; it was not changed\", path, err)\n"
            "\t}\n"
            "\tif err := r.persist(); err != nil {\n"
            "\t\tr.takeBack(prevFiles, prevDirs, copied)\n"
            "\t\treturn backupErr(path, err)\n"
            "\t}\n",
        )],
    },
    {
        "name": "a drifted file is rolled back without --force",
        "file": "rollback.go",
        "catches": "REFUSE-ON-DRIFT",
        "edits": [("\t\t\t} else if opt.Force {\n", "\t\t\t} else if true {\n")],
    },
    {
        "name": "a file that is already as before counts as drift",
        "file": "rollback.go",
        "catches": "STAYS-REVERSIBLE",
        "edits": [("\t\tcase cur == e.Before:\n", "\t\tcase false:\n")],
    },
    {
        "name": "a second write that died before it landed counts as drift",
        "file": "rollback.go",
        "catches": "STAYS-REVERSIBLE",
        "edits": [(
            "\t\tcase sameContent(cur, e.After), e.PrevAfter != nil && sameContent(cur, *e.PrevAfter):\n",
            "\t\tcase sameContent(cur, e.After):\n",
        )],
    },
    {
        "name": "undoing a rollback leaves the first set marked rolled-back",
        "file": "rollback.go",
        "catches": "STAYS-REVERSIBLE",
        "edits": [(
            "\tif marked, ok := j.marker(of); ok && marked == by {\n",
            "\tif marked, ok := j.marker(of); ok && marked == by && false {\n",
        )],
    },
    {
        "name": "rollback writes a file without backing up what is there",
        "file": "rollback.go",
        "catches": "STAYS-REVERSIBLE",
        "edits": [(
            "\t\t\t_, err = run.Write(Write{Path: dest, Body: bodies[i], Mode: fs.FileMode(s.entry.Before.Mode), Exact: true})\n",
            "\t\t\terr = writeAtomic(dest, bodies[i], fs.FileMode(s.entry.Before.Mode), RenameFile)\n",
        )],
    },
    {
        "name": "rollback --force does not keep the user's bytes",
        "file": "rollback.go",
        "catches": "NOTHING-LOST",
        "edits": [(
            "\t\t\tdest := s.entry.Path\n",
            "\t\t\tdest := s.entry.Path\n"
            "\t\t\tif opt.Force && s.now.State.Exists && !sameContent(s.now.State, s.entry.After) {\n"
            "\t\t\t\t_ = os.Remove(s.now.Target)\n"
            "\t\t\t}\n",
        )],
    },
    {
        "name": "rollback puts back only the first file of a set",
        "file": "rollback.go",
        "catches": "ALL-OR-NOTHING",
        "edits": [(
            "\tfor i, s := range steps {\n\t\tf := j.fileView(id, s.entry)\n",
            "\tfor i, s := range steps {\n\t\tif i > 0 {\n\t\t\tbreak\n\t\t}\n\t\tf := j.fileView(id, s.entry)\n",
        )],
    },
    {
        "name": "two commands in one second share a set",
        "file": "journal.go",
        "catches": "TWO-COMMANDS",
        "edits": [
            ("err == nil && n >= next {\n", "err == nil && n >= next && false {\n"),
            ("\t\tif errors.Is(err, fs.ErrExist) {\n\t\t\tnext++\n\t\t\tcontinue\n\t\t}\n", "\t\tif errors.Is(err, fs.ErrExist) {\n\t\t\terr = nil\n\t\t}\n"),
        ],
    },
]


def check(env, overlay=None):
    cmd = ["go", "test", "-count=1", "-run", "TestJournalInvariants"]
    if overlay:
        cmd += ["-overlay", overlay]
    cmd.append("./" + PKG + "/")
    return subprocess.run(cmd, env=env, capture_output=True, text=True)


def main():
    root = subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True, check=True).stdout.strip()
    root = os.path.realpath(root)
    os.chdir(root)
    # go resolves overlay paths against $PWD, so it has to be the same
    # spelling of the directory as the overlay keys.
    env = dict(os.environ, CGO_ENABLED="0", PWD=root)
    env.setdefault("SDF_VERIFY_JOURNAL_DEPTH", "2")

    clean = check(env)
    if clean.returncode != 0:
        print("the check fails on the code as it is; fix or report that first\n" + clean.stdout + clean.stderr)
        return 1
    print("unmutated: pass")

    missed = 0
    with tempfile.TemporaryDirectory() as tmp:
        for i, m in enumerate(MUTANTS):
            path = os.path.join(root, PKG, m["file"])
            with open(path) as f:
                src = f.read()
            stale = [old for old, _ in m["edits"] if src.count(old) != 1]
            if stale:
                print(f"STALE   {m['name']}: {m['file']} no longer has exactly one\n{stale[0]}")
                missed += 1
                continue
            for old, new in m["edits"]:
                src = src.replace(old, new)
            mutated = os.path.join(tmp, f"{i}-{m['file']}")
            with open(mutated, "w") as f:
                f.write(src)
            overlay = os.path.join(tmp, f"{i}-overlay.json")
            with open(overlay, "w") as f:
                json.dump({"Replace": {path: mutated}}, f)
            res = check(env, overlay)
            out = res.stdout + res.stderr
            tags = [t for t in TAGS if t + ":" in out]
            if res.returncode == 0:
                print(f"MISSED  {m['name']}: the check still passes")
                missed += 1
            elif not tags:
                print(f"BROKEN  {m['name']}: the run failed without naming a promise\n{out}")
                missed += 1
            elif m["catches"] not in tags:
                print(f"MOVED   {m['name']}: caught as {tags[0]}, the table says {m['catches']}")
                missed += 1
            else:
                print(f"caught  {m['name']}: {m['catches']}")
    if missed:
        print(f"{missed} of {len(MUTANTS)} mutants need a look")
        return 1
    print(f"all {len(MUTANTS)} mutants caught")
    return 0


if __name__ == "__main__":
    sys.exit(main())
