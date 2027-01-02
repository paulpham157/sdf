Closes #549

## Summary

`sdf-server` now requires per-user, scoped tokens and serves a remote Decision API. The solo receiver in `sdf serve` and `sdf start` is unchanged.

```diff
 on(sdf-server start)
+  refuse unless pepper and one active token exist
+  refuse non-loopback bind without --tls-cert/--tls-key (TLS 1.2+)
 on(request)
-  optional shared --otlp-token
+  /health -> 200
+  Origin on ingest -> 403
+  verify token: HMAC-SHA-256(pepper, secret), constant time -> 401
+  check scope (u ingest:write, q query:read, r +ledger:moderate, a admin:*) -> 403
+  stamp actor_id from the token
+  serve /v1/summary, /v1/brief, /v1/decisions[/edges|/retractions]
+on(UI request)
+  POST /login exchanges a token for a session cookie; writes need X-CSRF-Token
```

```text
sdf token create|list|revoke
sdf init --server URL          -> ~/.sdf/config/client.json
sdf --server URL summary | decision add|link|list|brief
sdf sync push --server URL     -> idempotent through dedup_key
sdf hook emit                  -> sends the stored credential
credential: SDF_TOKEN_FILE, OS keychain, ~/.config/sdf/credentials (0600)
```

## Evidence

- **Before** (`8ea0684`, `00-before.txt`): `sdf-server` starts with no token. Unauthenticated `POST /v1/logs` and `GET /api/summary` return 200, and gRPC export returns OK.
  **After** (`61fdea4`): `sdf-server` exits 1 and names `sdf token create`. Unauthenticated ingest and UI API return 401, and gRPC export returns `Unauthenticated`.

| Done Criterion | Status | Evidence |
| --- | --- | --- |
| Every `sdf-server` start, localhost included, exits non-zero and names `sdf token create` unless a pepper and one active token exist. The shared `--otlp-token` no longer authorizes it. | shown | `01-startup-gate.txt` |
| `sdf token create --kind K --user NAME` on the server host prints one token `sdf_<kind>_<id>_<secret><crc>` with a 16-char base32 id, a 256-bit base62 secret, and a 6-char CRC32. | shown | `02-token-format.txt` |
| Tables `principals` and `auth_tokens` hold only `HMAC-SHA-256(pepper, secret)`, the 32-byte pepper is a `0600` file outside the database, and verification is constant time with a dummy HMAC for an unknown id. | shown | `03-token-storage.txt` |
| Kinds map to scopes: `u` has `ingest:write`, `q` has `query:read`, `r` has `query:read` and `ledger:moderate`, `a` has `admin:*`. | shown | `04-06-scopes.txt` |
| Without a token, HTTP ingest, the `/v1` API, and every UI `/api/*` route return 401, gRPC ingest is refused, and `/health` returns 200. | shown | `05-unauthenticated.txt` |
| Ingest needs `ingest:write`, `GET /v1/brief`, `GET /v1/summary`, `GET /v1/decisions` and the UI need `query:read`, and `POST /v1/decisions` and `POST /v1/decisions/edges` need `ledger:moderate`. A missing scope gets 403. | shown | `04-06-scopes.txt` |
| A token revoked with `sdf token revoke --id ID` is refused within 5 seconds. | shown | `07-revoke.txt` |
| The server stamps `actor_id` from the token on records and decisions, and client-sent `user.id`, `team.id`, or `decided_by` cannot change it. | shown | `08-actor-id.txt` |
| Ingest refuses an `Origin` header. UI login exchanges a token for a session cookie, and a state-changing UI request without a CSRF token is refused. | shown | `09-origin-session-csrf.txt`, `09-ui-login.png` |
| With `--tls-cert` and `--tls-key`, HTTP and gRPC ingest accept TLS 1.2 or newer and refuse TLS 1.1. A non-loopback bind without TLS is refused. | shown | `10-tls.txt` |
| `sdf --server URL` runs `decision add`, `decision link`, `decision list`, `decision brief`, and `summary` against the server and leaves the local database untouched. | shown | `11-remote-cli.txt` |
| Running `sdf sync push --server URL` twice leaves one copy of each decision and edge through `dedup_key`. | shown | `12-sync-push.txt` |
| `sdf init --server URL` writes `server_url` to `~/.sdf/config/client.json`, which `SDF_SERVER_URL` and `--server` override. A non-loopback client URL must be https. | shown | `13-client-config.txt` |
| The client credential comes from `SDF_TOKEN_FILE`, the OS keychain, or `~/.config/sdf/credentials`, and a credential file looser than `0600` is refused. | shown | `14-credentials.txt` |
| `sdf hook emit` sends the stored credential as a Bearer token and reaches an authenticated `sdf-server`. No token appears in process arguments or logs. | shown | `15-hook-emit.txt` |
| The receiver in `sdf serve` and `sdf start` is unchanged, and `go test ./...` passes. | shown | `16-solo-receiver.txt`, `16-go-test.txt` |
| `docs/receiver.md` and `CHANGELOG.md` describe the change and how an existing `sdf-server` user upgrades. | shown | `17-docs.txt` |

Notes:

- Constant-time comparison and the dummy HMAC were confirmed by inspecting `internal/auth/auth.go`.
- The sandbox has no OS keychain, so the keychain path was exercised with a stand-in `secret-tool`. The macOS `security` path was not run.
- `go test ./...` passed once the real `node` binary replaced the sandbox's `node` wrapper on `PATH`. Both runs are in `16-go-test.txt`.

## Merge Danger

**Door:** two-way

The schema change only adds tables and columns, and existing rows are kept.

**Blast Radius:** breaking

Every existing `sdf-server` deployment stops starting until its operator runs `sdf token create`, gives each exporter a token, and adds TLS for exposed binds. `docs/receiver.md` has the upgrade steps. Losing `~/.sdf/config/auth-pepper` invalidates all tokens.
