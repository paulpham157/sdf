# Lite and shared server: gaps before coding

Research note, 2026-12-10. Read-only. No code edits, no commits, no merges, no pushes, no GitHub comments.

Code and docs source: `origin/main` of `paulpham157/sdf`, commit `e44b91c08d02dced96437f072f8308b865ff3ced`. Worker `lite-275` read guest worktree `/home/user/orca/workspaces/sdf-core/lite-275`, branch `e2b-worker/lite-275`, same SHA, no new commits. Fetching back to the coordinator worktree confirmed `HEAD` and `e2b/e2b-worker/lite-275` share the same SHA, empty diff, no `sk-`, `ghp_`, or `CLOUDFLARE_API_TOKEN=`. No merge.

The decisions below are from the repo owner, settled for this research pass. The bodies of [ticket 275](https://github.com/paulpham157/sdf/issues/275) and [ticket 277](https://github.com/paulpham157/sdf/issues/277) on GitHub, along with the 2026-12-03 comments, still show the (a) (b) (c) menu and a waiting-for-choice label. A research note from the same day, before the lite/client decision, noted that menu was still open. This file does not re-pick from that menu. That menu is history.

## Settled decisions

- Anyone installing the lite or client build does not also install a full sdf server.
- A solo user installs lite.
- Multiple users share one server. That is the path for ticket 277.
- There is no SPEC. This note does not implement anything.

## Four facts in the code

### Hooks only send trusted traffic to loopback

Git hooks have no URL outside a narrow loopback set. `hookLogsURL` in `internal/setup/githook.go` only accepts an empty host, `localhost`, `127.0.0.1`, or `::1`. Any other host returns the error `git hooks only post to loopback`. `127.0.0.2` is not in this set.

Session hooks can still POST to a configured URL, but the token is only sent when `loopbackURL` in `internal/setup/sessionhook.go` is true: scheme `http`, host `localhost` or `net.IP.IsLoopback` (both `127.0.0.0/8` and `::1`). `hookTokenShFor` leaves `sdf_auth` empty when the URL does not qualify. `docs/receiver.md`, section “Hooks and the token”, states that the token only goes to `localhost`, `127.0.0.0/8`, or `::1`, because hooks use plain HTTP. With `sdf init AGENT --host` pointing at another host, the session hook neither reads nor sends the token.

`docs/receiver.md` also says `sdf serve` rejects non-loopback `Host` headers. `httphost.Allowed` (`internal/httphost/host.go`) always allows `localhost`, `127.0.0.1`, and `::1`, and also allows the host the process was told to bind, so a non-loopback `--ui-addr` still works. The `Host` filter is not auth.

### Bearer is one shared secret

`authorizedBearer` in `internal/server/auth.go` compares the `Bearer` header against a single `s.Token`, using `bearerMatches` with constant-time comparison. There is no user list, principal, or ACL. `requiresAuth` only applies to POST requests to `writePaths`: `/v1/traces`, `/v1/metrics`, `/v1/logs`, `/v1/sessions`. When the token is empty, the receiver is open (`requiresAuth` returns false, `authorizedBearer` returns true). `resolveServeOTLPToken` in `internal/cli/otlp_token.go` reads one value from `--otlp-token`, `--otlp-token-file`, `SDF_OTLP_TOKEN`, or `SDF_OTLP_TOKEN_FILE`. Hooks read the same two environment variables.

### Redaction runs in Store.Insert, after the agent has already sent

`Store.Insert` (`internal/store/store.go`) calls `record.RedactWith` before writing. `record.Redact` (`internal/record/redact.go`) runs before storage, after receipt. The HTTP path decodes first and then calls `insertRecords` (`internal/server/http.go`). The gRPC path does the same (`internal/server/grpc.go`). There is no redaction in hooks or in the exporter before POST. Prompt, tool, and error contents have already left the machine in the OTLP body.

### Postgres is only mentioned for a central SDF

Item 5 in the phased plan section of `docs/design/storage-concurrency.md`: Postgres or another server is only an optional backend if a multi-user central SDF is chosen under issue 275. It is not the local default. A durable queue, if that central service exists, sits in front of it per issue 277, and is not added to the local insert path. The store opens SQLite. `docs/adr` has no Postgres decision. The Postgres lines in `docs/outcomes.md` are decision examples, not a backend.

## Four gaps that must be resolved before coding

### 1. Per-user auth

The current mechanism is one shared `Server.Token`. For multiple users to share one server without sharing the same secret, there is no way for each user to authenticate separately, and no way to attach records to that user. Files: `internal/server/auth.go`, `internal/cli/otlp_token.go`.

### 2. Where redaction runs on the path to a shared server

Redaction only runs in `Store.Insert` on the receiving machine, after OTLP decoding. Local redaction does not currently run before data leaves the machine. Before coding, we must settle where redaction runs on the sending machine. Files: `internal/store/store.go`, `internal/server/http.go`, `internal/record/redact.go`.

### 3. Hooks to a non-loopback server

Git hooks have no path for this: `hookLogsURL` returns an error. Session hooks have a POST path (`internal/setup/setup.go` writes `http://host:port` into the exporter), but the token is dropped and the hook reports a non-loopback host. Before coding, we must settle the hook and exporter path to a shared server. Files: `internal/setup/githook.go`, `internal/setup/sessionhook.go`.

### 4. What lite installs vs. what server installs

There is only one binary. `sdf install` (`cmdInstall` in `internal/cli/install.go`) creates `~/.sdf/{bin,config,log,data}`, copies this binary, does not start the daemon, and tells the user to run `sdf start`. There is no lite package or client package separate from the server. The repo has no product named lite. `storage-paths-lite.ts` in a comment in `internal/setup/qwen.go` is a Qwen file, not an SDF install.

Against the settled decisions: lite for a solo user must not ship a full server. Multiple users sharing one server follows ticket 277, with a durable queue in front of the central SDF, not stuffed into the local insert path. Before coding, we must settle the install boundary between lite and server. Files: `internal/cli/install.go`, `README.md`, `docs/design/storage-concurrency.md`.
