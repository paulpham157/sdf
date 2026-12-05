# SDF

Shared language for the SDF collector and the coding agents it observes.

## Language

**Grok Build**:
xAI's official terminal coding agent, invoked as `grok` (repository `xai-org/grok-build`). sdf's tool name is `grok`. The binary's OTLP `service.name` is `grok-cli`, which sdf stores as sent and reads as `grok`.
_Avoid_: Grok CLI (for this product), grok-dev, superagent-ai/grok-cli

**Antigravity CLI**:
Google's terminal coding agent, invoked as `agy`. Distinct from **Gemini CLI** even though both use paths under `~/.gemini/`.
_Avoid_: Gemini, gemini-cli (for this product), Antigravity App, Antigravity IDE

**Gemini CLI**:
Google's separate `@google/gemini-cli` agent with its own native OTLP `telemetry` settings in `~/.gemini/settings.json`.
_Avoid_: agy, Antigravity

**Hook export**:
Agent lifecycle events turned into SDF signals by installed hooks (for example session open/close posts), used when the agent has no **native OTLP** path.
_Avoid_: telemetry (alone), product telemetry

**Native OTLP**:
Agent-built export of traces, metrics, or logs to an OTLP endpoint without an SDF-installed hook adapter.
_Avoid_: Enable Telemetry (Google product opt-in unrelated to user OTLP)

**Session open**:
The explicit start edge of an agent session that SDF records (for **Antigravity CLI**, from the `SessionStart` hook). Close may be absent; the window can still be inferred from later records.
_Avoid_: SessionEnd (for Antigravity CLI — that hook does not exist there)

**Stop reminder**:
A once-per-session refusal of agent stop that asks whether unrecorded decisions exist. Polarity is agent-specific (for **Antigravity CLI**, refuse-stop is `continue`, not `block`).
_Avoid_: SessionEnd, block (as the universal refuse-stop token)
