## Quickstart

You need a supported coding agent already installed, and Go 1.26 or
newer.

```bash
go install github.com/paulpham157/sdf/cmd/sdf@main
sdf install
sdf start
sdf status
```

On macOS and Linux, `sdf start` runs the receiver in the background.
`sdf status` shows whether it is running. Stop it with `sdf stop`.
`sdf serve` is the foreground command, for people developing SDF.
On Windows, `sdf start` runs the receiver in the background the same way.
`sdf status` and `sdf stop` manage that daemon.

`sdf install` creates `~/.sdf/{bin,config,log,data}`, copies the binary to
`~/.sdf/bin/sdf`, and migrates known files from `~/.config/sdf`. It prints
PATH guidance and does not edit shell rc files. `sdf start` self-daemonizes
and writes rotating logs under `~/.sdf/log/`. Both `serve` and `start`
default the store to `~/.sdf/data/sdf-telemetry.sqlite`. `sdf serve` and
`sdf start` listen for OTLP/HTTP on `127.0.0.1:4318`. `sdf-server` listens
for that HTTP port, for OTLP/gRPC on `127.0.0.1:4317`, and serves the UI at
<http://127.0.0.1:4320/>. In another terminal:

```bash
sdf init claude-code --write   # or codex, pi, qwen, grok
sdf init --check
```

Restart the agent so it reads the new settings, use it as usual, then
open the UI served by `sdf-server` at <http://127.0.0.1:4320/>, or run
`sdf summary`. The default store is `~/.sdf/data/sdf-telemetry.sqlite`,
the same file the daemon writes. `SDF_DB` or `--db` selects another file.
When `~/.sdf/config/serve.json` sets `db`, that path is the default.
A `sdf-telemetry.sqlite` in the current directory is not used unless one
of those names it.

`go install` puts `sdf` in `$(go env GOPATH)/bin` (usually `~/go/bin`);
keep that directory on your `PATH`. If `sdf version` says `command not
found`, run `export PATH="$(go env GOPATH)/bin:$PATH"` and add that line
to your shell profile.

`@main` installs the current tip of the `main` branch, and `sdf version`
prints a pseudo-version. Do not use `@latest` for the steps above. The
only release tag is `v0.1.0`, which `@latest` resolves to, and it has no
`sdf install`, `start`, `stop`, `status`, `restart`, or `rollback`, no
`~/.sdf` layout, and no `sdf verify --decision`. On `v0.1.0`, `sdf install`
exits 2 with `unrecognized command "install"`. The prebuilt archives on
[GitHub Releases](https://github.com/paulpham157/sdf/releases/tag/v0.1.0)
are that same `v0.1.0` build. To build `main` from a clone instead (no C
compiler needed), see [Development setup](CONTRIBUTING.md#development-setup);
run `./sdf install` from the clone.

Without `--write`, `sdf init` only prints the exporter settings.

