# `.grok/` — shared Grok Build pack (sdf-core)

Committed allowlisted skills/agents/workflows so clones and E2B guests share the
same Matt → pstack loop. Content is synced from host `~/.grok` via
`overlay.manifest` + `scripts/sync-grok-overlay.sh`.

| Path | Role |
| --- | --- |
| `overlay.manifest` | Allowlist (`[skills]`, optional `[skills.local]`, agents, workflows) |
| `scripts/sync-grok-overlay.sh` | Re-copy from `~/.grok` (does not overwrite config/lsp/README) |
| `skills/` | Pipeline + stack skills (Go/GitHub/domain-modeling) |
| `agents/` | `poteto-agent`, `test-writer`, `comment-sicko` |
| `workflows/` | `implement-spec.js`: a `test-writer` agent commits the tests, the commit is sealed, a second agent writes the code, the seal is checked |
| `config.toml` / `lsp.json` | Repo permissions + LSP |

## Sync

```bash
./.grok/scripts/sync-grok-overlay.sh
```

`[skills.local]` entries stay in-repo (symlinks/stubs) and are never overwritten
from home. Do not put secrets, auth, bin, or token-bearing MCP here.

Trust this folder so project skills load (`grok inspect` → `project`).
