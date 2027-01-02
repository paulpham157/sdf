---
name: verify-sdf-ui
description: "Drive the sdf local UI the way a user does and keep the proof. Use for the Sessions page, its 20-session pages, and the recall review choices on that page, or any time those have to be shown in a browser rather than a Go test."
---

# Verify sdf UI

The local UI is served by `sdf-server`, not by `sdf serve`. This skill builds `./cmd/sdf-server` once, seeds a throwaway `HOME`, and opens the Sessions page in BrowserOS neo. It does not install Playwright, Puppeteer, Selenium, or headless Chrome. It does not read or write the real `~/.sdf`, and it does not stop or restart a daemon that is already running. It does not bind 4317, 4318, or 4320.

Evidence lives in `~/.cache/verify-sdf-ui/runs/<stamp>/`. Cleanup deletes the throwaway home and the server this run started. It leaves the proof files in place.

`verify-sdf` drives the `sdf` CLI. It does not open this page. Use this skill for the page.

## Launch

From the repo root:

```bash
stamp=$(date -u +%Y%m%dT%H%M%SZ)
export VERIFY_SDF_UI_EVIDENCE="$HOME/.cache/verify-sdf-ui/runs/$stamp"
mkdir -p "$VERIFY_SDF_UI_EVIDENCE"
export VERIFY_SDF_UI_BIN="$VERIFY_SDF_UI_EVIDENCE/sdf-server"
export VERIFY_SDF_UI_REPO="$PWD"
CGO_ENABLED=0 go build -o "$VERIFY_SDF_UI_BIN" ./cmd/sdf-server
.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh up
```

`up` writes a database at `$VERIFY_SDF_UI_EVIDENCE/home/.sdf/data/sdf-telemetry.sqlite` and a review file at `$VERIFY_SDF_UI_EVIDENCE/home/.sdf/recall-review.json`. The server is started with `HOME` set to that throwaway home, `SDF_RECALL_REVIEW` set to that review file, and `--db` pointing at that database. HTTP and gRPC listen on 127.0.0.1 at free ports that are not 4317 or 4318. The UI listens on 127.0.0.1 at a free port that is not 4320.

`sdf-server` requires a token. `up` creates a throwaway `r` token for user `verify-ui` and keeps it, its pepper, and the header file that every HTTP step sends under `$VERIFY_SDF_UI_EVIDENCE/home`. Cleanup deletes them. Do not print the token or copy it into proof files.

Ready means `url.txt` exists, `doctor` exits 0, and `GET /api/snapshot?limit=1` returns JSON with `total`, `limit`, and `sessions`. The seed is 25 sessions, so the next page is real. Insert keeps prompt text (`KeepContent`). The review file has 21 sessions: `sess-24` (newest, on the first page) carries the decision statement and the commit link, and `sess-04` (first session of the next page) carries the label that must stay off the first page. The snapshot JSON does not repeat stored prompt text. Page 1 still has to omit `sess-04` and that session's review label.

The server is detached with `perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV'`. Its pid is `server.pid`.

## Doctor

Run this before a drive when the page looks wrong. It only reads.

```bash
.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh doctor
```

This has to succeed:

- `server.pid` is a live process.
- That pid is the only listener on the UI port in `port-ui.txt`.
- That pid is not listening on 4317, 4318, or 4320.
- `GET /api/snapshot?limit=1` returns `limit` 1 and a `total`.

If the pid is dead, repeat Launch. Do not point `VERIFY_SDF_UI_BIN` at a binary this run did not build, and do not point `--db` at a database outside the throwaway home.

## Drive

Read `features/README.md` and the feature file before driving. Two HTTP captures run against the server Launch started:

```bash
.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh http
.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh bounds
```

`http` saves the default `GET /api/snapshot`, `GET /api/snapshot?offset=20`, `GET /api/recall/review?limit=20&offset=0`, and `GET /api/decisions`. `bounds` records that `.github/workflows/recall-live.yml` is unchanged against `14005e3efa7a5ac7b18ab0fdb772792d69856833` and that the branch does not close issue 284.

The page itself is BrowserOS neo (`browseros-neo`, its `run` tool). Open one tab, drive it, and close it in the same `run`. Pass a long script as `$file:` to `CallDynamicTool`. `.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh script` fills in the URL and the token and prints the path of the filled script. The script signs in through the `Access token` form, opens `<url>/#/sessions`, checks the first page, clicks Next, returns, and clicks the first `accept` button, and returns the four screenshots.

After that click:

```bash
.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh after
```

`after` reads the review file and `GET /api/decisions` again. Do not call a Go test and call that the proof.

A change a person sees on the page also runs once against the base commit, with a second throwaway home and a `sdf-server` built in `git worktree add --detach /tmp/e2b-ticket-545-base 14005e3efa7a5ac7b18ab0fdb772792d69856833`. Save those shots with the prefix `before-`, then `git worktree remove /tmp/e2b-ticket-545-base`. If that server cannot serve the page, record `no before screenshot`.

## Evidence

Each feature directory under the run contains the request, the response, and `result.txt` (`pass` lines or the first failed check).

A proof shows the action and the state it leaves:

- For the page, a screenshot before the click and one after it. Copy the image out of BrowserOS tool output (`~/.browseros/tool-output/<session>/<outputId>/`) into the feature directory. `read_output` is the fallback when the tool result names an output id and no file is obvious.
- For the snapshot and the review routes, the request URL and the response JSON.
- For a saved choice, `review-before.json` and `review-after.json`, plus `decisions-before.json` and `decisions-after.json`.
- For the workflow and issue 284, `bounds/command.txt`, `bounds/exit-code.txt`, and `bounds/result.txt`.

The seed contains no key and no real account. Mocks are not used. The review file is a local file the page reads. The drive does not call GitHub.

## Cleanup

Stop only the pid in `server.pid`:

```bash
.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh down
rm -rf "$VERIFY_SDF_UI_EVIDENCE/home"
rm -f "$VERIFY_SDF_UI_BIN"
```

Do not kill by process name. Leave `url.txt`, `manifest.json`, `server-stdout.txt`, `server-stderr.txt`, and every feature directory in place. A cleanup that deletes those files failed. Remove the base worktree if Launch created one.

## Helpers

`.grok/skills/verify-sdf-ui/scripts/drive-recall-ui.sh` is the server and HTTP harness. Invoke it with `VERIFY_SDF_UI_BIN` and `VERIFY_SDF_UI_EVIDENCE` set. `up` also needs `VERIFY_SDF_UI_REPO`.

`.grok/skills/verify-sdf-ui/scripts/drive-seed.go` creates the 25 sessions, the review file, and the throwaway token. `up` runs it. Do not run it against a database outside the throwaway home.

`.grok/skills/verify-sdf-ui/scripts/drive-sessions.js` is the BrowserOS `run` body. `drive-recall-ui.sh script` replaces `__BASE__` and `__TOKEN__`; pass the file it prints to the `run` tool.

Keep the map current with `/maintain-verification-skill` when the Sessions page or the review section changes.
