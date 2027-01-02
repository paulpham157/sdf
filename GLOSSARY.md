# SDF

Shared language for the SDF collector and the coding agents it observes.

## Language

**SDF home**:
The per-user directory `~/.sdf` that holds `bin/`, `config/`, `log/`, and `data/` after `sdf install`. Default daemon PID is `~/.sdf/sdf.pid`, serve settings are `~/.sdf/config/serve.json`, and the default telemetry store for `serve`, `start`, and the other commands is `~/.sdf/data/sdf-telemetry.sqlite` (`SDF_DB` or `--db` overrides; an existing `./sdf-telemetry.sqlite` is still used when neither is set).
_Avoid_: XDG config alone, `/var/log` as the default process log location

**Daemon mode**:
`sdf start` / `stop` / `status` / `restart` self-daemonize on macOS, Linux, and Windows (setsid on macOS and Linux; a detached process on Windows; no launchd, systemd, or Windows Service requirement). Process logs go to `~/.sdf/log/sdf.log` and `~/.sdf/log/sdf-error.log`. Foreground collection stays `sdf serve`.
_Avoid_: systemd service (as the required supervisor), `serve --daemon` as the primary API

**Forwarder**:
The mode `sdf serve --forward` and `sdf start --forward` run in. It accepts OTLP/HTTP from agents on loopback, redacts each batch, queues it in `~/.sdf/spool`, and delivers it to the configured `sdf-server` with the user's stored credential. It writes nothing to the local store.
_Avoid_: proxy, relay

**Backup journal**:
The directory `~/.sdf/backups` inside **SDF home** that holds every **Backup set**. sdf copies a user file there before it changes that file, and refuses to change the file when the copy cannot be made.
_Avoid_: `.sdf-bak` sibling, backup folder, undo log

**Backup set**:
The record of one sdf command run that changed user files: the files it created, overwrote or removed, and a copy of each file as it was before. `sdf rollback` lists, reverts and prunes sets in the **Backup journal**, and a revert is itself a new set.
_Avoid_: snapshot, restore point, checkpoint

**Grok Build**:
xAI's official terminal coding agent, invoked as `grok` (repository `xai-org/grok-build`). sdf's tool name is `grok`.
_Avoid_: the community npm package `grok-dev` (repository superagent-ai/grok-cli)

**External stream**:
Grok Build's documented **Native OTLP** export of logs and metrics. It carries no traces.
_Avoid_: internal spans, trace upload

**Internal spans**:
Grok Build's span export, separate from the **External stream** and from product trace upload.
_Avoid_: trace upload, external stream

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

**Exists**:
A recorded fact that a commit object is present in the checkout an **implements** edge names. It is not authenticity: an agent can create a real commit.
_Avoid_: verified

**Unverified**:
An **implements** edge whose **exists** flag is false, because the commit object was not confirmed in that checkout. A row git was not asked about is still unverified, and it is not the NULL of a manual link.
_Avoid_: verified, inauthentic

**Session label**:
A small set of short analysis tags stored once per session by `sdf label`: variant, harness fingerprint, parent run id, phase, trial index, task, stop reason, and gate. Each text value is at most 64 characters. The tags say which setup a session ran. They are not ticket progress and they are not coordinator state.
_Avoid_: workflow state, ticket status, OTEL resource attributes as the label path

**Compare report**:
The `sdf compare` grouping of labelled sessions by variant, by task and variant, and by parent run, with computed cost, merge outcome, and a 95% Wilson interval of `gate=pass`.
_Avoid_: evaluation runner, benchmark import
