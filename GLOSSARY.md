# SDF

Shared language for the SDF collector and the coding agents it observes.

## Language

**Grok Build**:
xAI's official terminal coding agent, invoked as `grok` (repository `xai-org/grok-build`). sdf's tool name is `grok`.
_Avoid_: the community npm package `grok-dev` (repository superagent-ai/grok-cli)

**Hook export**:
Agent lifecycle events turned into SDF signals by installed hooks (for example session open/close posts), used when the agent has no **native OTLP** path.
_Avoid_: telemetry (alone), product telemetry

**Native OTLP**:
Agent-built export of traces, metrics, or logs to an OTLP endpoint without an SDF-installed hook adapter.
_Avoid_: Enable Telemetry (Google product opt-in unrelated to user OTLP)

**Session open**:
The explicit start edge of an agent session that SDF records from a SessionStart hook. Close may be absent; the window can still be inferred from later records.

**Stop reminder**:
A once-per-session refusal of agent stop that asks whether unrecorded decisions exist. Polarity is agent-specific (Pi uses `continue`; Claude Code and Codex use `block`).
_Avoid_: SessionEnd, block (as the universal refuse-stop token)
