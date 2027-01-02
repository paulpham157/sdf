package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/setup"
)

// command is one top-level subcommand and the line sdf --help shows for it.
type command struct {
	name, summary string
}

var commands = []command{
	{"serve", "Run the loopback OTLP/HTTP receiver (foreground). gRPC and the UI are sdf-server."},
	{"install", "Create ~/.sdf, copy this binary to ~/.sdf/bin/sdf, migrate ~/.config/sdf"},
	{"start", "Self-daemonize the OTLP receiver (macOS/Linux/Windows); logs under ~/.sdf/log/"},
	{"stop", "Stop the sdf daemon recorded in ~/.sdf/sdf.pid"},
	{"status", "Show whether the daemon is running and where PID, DB, and logs live"},
	{"restart", "Stop then start the daemon with the saved or flag config"},
	{"summary", "Print one block per stored session (tokens, cost, tools, outcome)"},
	{"check", "Run the case set embedded in the binary against the summary"},
	{"init", "Print or write an agent's telemetry settings; --check probes the receiver"},
	{"prices", "Refresh the cached OpenRouter price table (the only network call for prices)"},
	{"rollback", "List the backup sets sdf keeps of the files it changed, roll one back, or prune them"},
	{"decision", "Record, link, list, or retract decisions (" + strings.Join(decisionSubcommands(), ", ") + ")"},
	{"audit", "Verify the hash-chained ledger, or print its head"},
	{"report", "Print a task, its criteria, evidence, and verdict hashes from the ledger"},
	{"verify", "Warn when the working tree lacks an active decision or a test that fails without the change"},
	{"redact", "Apply selective storage to rows already in a database"},
	{"import-sessions", "Backfill historical Claude Code and Grok session files"},
	{"ingest-session", "Store reasoning blocks from a copied Grok session folder"},
	{"hook", "Remind once per session on agent stop, or POST a git or session hook body to loopback"},
	{"label", "Store short analysis tags for one session (variant, harness, task, gate)"},
	{"compare", "Group labelled sessions by variant, task, and parent run with cost"},
	{"reverts", "Report whether commits linked to labelled sessions were reverted"},
	{"token", "Create, list, or revoke per-user sdf-server tokens on the server host"},
	{"sync", "Push local decisions and edges to sdf-server"},
	{"version", "Print the version, commit, build date, Go version, and platform"},
}

// initAgents are the agent names sdf init accepts, in the order help lists them.
var initAgents = setup.SupportedAgents

func knownCommand(name string) bool {
	for _, c := range commands {
		if c.name == name {
			return true
		}
	}
	return false
}

func writeTopHelp(w io.Writer) {
	var b strings.Builder
	b.WriteString(usageLine + "\n\n")
	b.WriteString("Start here: sdf install, then sdf start (or sdf serve in a terminal), then\n")
	b.WriteString("sdf init <agent> --write, restart the agent, and run sdf summary.\n")
	b.WriteString("gRPC and the UI are the sdf-server binary.\n")
	b.WriteString("sdf --server URL <summary|decision add|link|list|brief> runs against sdf-server.\n\n")
	b.WriteString("Commands:\n")
	for _, c := range commands {
		fmt.Fprintf(&b, "  %-9s %s\n", c.name, c.summary)
	}
	b.WriteString("\nAgents for init: " + strings.Join(initAgents, ", ") + "\n")
	b.WriteString("Run sdf help <command> or sdf <command> --help for its flags.\n")
	fmt.Fprint(w, b.String())
}

// cmdHelp runs sdf help [command]: the top-level help, or the command's own
// --help output.
func cmdHelp(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeTopHelp(stdout)
		return 0
	}
	if len(args) > 1 {
		fmt.Fprintln(stderr, "usage: sdf help [command]")
		return 2
	}
	name := args[0]
	if name == "help" {
		writeTopHelp(stdout)
		return 0
	}
	if !knownCommand(name) {
		fmt.Fprintf(stderr, "unrecognized command %q; run sdf --help for the list\n", name)
		return 2
	}
	return mainWith([]string{name, "--help"}, stdout, stderr)
}

const serveHelp = `Runs the loopback OTLP/HTTP receiver. It does not listen for gRPC and it
does not serve the UI. Leave it running while an agent works; stop it with
Ctrl-C. OTLP/gRPC, the UI, and /api are the sdf-server binary.

  --host HOST            OTLP bind host (default 127.0.0.1; keep it on localhost)
  --port PORT            OTLP/HTTP port (default 4318)
  --db PATH              SQLite file (default ~/.sdf/data/sdf-telemetry.sqlite;
                         an explicit --db wins, then SDF_DB, then serve.json
                         db. A sdf-telemetry.sqlite in the current directory
                         is not used unless one of those names it)
  --otlp-token TOKEN     require Authorization: Bearer TOKEN on OTLP writes
  --otlp-token-file PATH read that token from a file`

const serverHelp = `Runs the OTLP receiver and, unless --no-ui, the read-only UI. Leave it running
while an agent works; stop it with Ctrl-C.

  --host HOST            OTLP bind host (default 127.0.0.1; beyond loopback needs TLS)
  --port PORT            OTLP/HTTP port (default 4318)
  --grpc-port PORT       OTLP/gRPC port (default 4317)
  --db PATH              SQLite file (default ~/.sdf/data/sdf-telemetry.sqlite;
                         an explicit --db wins, then SDF_DB, then serve.json
                         db. A sdf-telemetry.sqlite in the current directory
                         is not used unless one of those names it)
  --ui-addr HOST:PORT    UI address (default 127.0.0.1:4320)
  --no-ui                OTLP ports only
  --tls-cert PATH        PEM certificate for HTTP, gRPC, and the UI (TLS 1.2+)
  --tls-key PATH         PEM private key for that certificate
  --prices, --repo, --github, --budget   as for sdf summary, applied to the UI and /v1/summary

--otlp-token and --otlp-token-file are ignored here; use sdf token create.`

func limitsHelp() string {
	return fmt.Sprintf(`Resource limits apply to the OTLP/HTTP listener. Each flag overrides the matching environment variable. Omitting both uses the default. 0 is rejected; it does not disable the limit.

  --max-conns N              concurrent connections (default %d; SDF_MAX_CONNS)
  --max-conns-per-ip N       of those, from one remote address (default %d; SDF_MAX_CONNS_PER_IP). Not applied on a loopback --host unless this flag or SDF_MAX_CONNS_PER_IP is set. 0.0.0.0 keeps it.
  --max-conns-per-token N    authenticated requests in flight, not idle connections (default %d; SDF_MAX_CONNS_PER_TOKEN)
  --max-body-bytes N         one request body, including after gzip (default %d; SDF_MAX_BODY_BYTES)
  --max-inflight-bytes N     bytes buffered at once (default %d; SDF_MAX_INFLIGHT_BYTES)
  --read-header-timeout DUR  time to send headers (default %s; SDF_READ_HEADER_TIMEOUT)
  --read-timeout DUR         time to send an HTTP body (default %s; SDF_READ_TIMEOUT)
  --idle-timeout DUR         keep-alive idle time (default %s; SDF_IDLE_TIMEOUT)`,
		netlimit.DefaultMaxConns,
		netlimit.DefaultMaxConnsPerIP,
		netlimit.DefaultMaxConnsPerToken,
		netlimit.DefaultMaxBodyBytes,
		netlimit.DefaultMaxInFlightBytes,
		secondsLabel(netlimit.DefaultReadHeaderTimeout),
		secondsLabel(netlimit.DefaultReadTimeout),
		secondsLabel(netlimit.DefaultIdleTimeout),
	)
}

func limitsHelpServer() string {
	return fmt.Sprintf(`Resource limits apply to OTLP/HTTP, OTLP/gRPC, and the UI. Each flag overrides the matching environment variable. Omitting both uses the default. 0 is rejected; it does not disable the limit.

  --max-conns N              concurrent connections on each listener (default %d; SDF_MAX_CONNS)
  --max-conns-per-ip N       of those, from one remote address (default %d; SDF_MAX_CONNS_PER_IP). Not applied on a loopback --host unless this flag or SDF_MAX_CONNS_PER_IP is set. The UI still applies it. 0.0.0.0 keeps it.
  --max-conns-per-token N    authenticated requests in flight, not idle connections (default %d; SDF_MAX_CONNS_PER_TOKEN)
  --max-body-bytes N         one request body, including after gzip (default %d; SDF_MAX_BODY_BYTES)
  --max-inflight-bytes N     bytes buffered at once (default %d; SDF_MAX_INFLIGHT_BYTES)
  --read-header-timeout DUR  time to send headers (default %s; SDF_READ_HEADER_TIMEOUT)
  --read-timeout DUR         time to send an HTTP body or a gRPC message (default %s; SDF_READ_TIMEOUT)
  --idle-timeout DUR         keep-alive idle time (default %s; SDF_IDLE_TIMEOUT)`,
		netlimit.DefaultMaxConns,
		netlimit.DefaultMaxConnsPerIP,
		netlimit.DefaultMaxConnsPerToken,
		netlimit.DefaultMaxBodyBytes,
		netlimit.DefaultMaxInFlightBytes,
		secondsLabel(netlimit.DefaultReadHeaderTimeout),
		secondsLabel(netlimit.DefaultReadTimeout),
		secondsLabel(netlimit.DefaultIdleTimeout),
	)
}

func secondsLabel(d time.Duration) string {
	return fmt.Sprintf("%ds", int64(d/time.Second))
}

const summaryHelp = `Prints one block per stored session, then the unattributed records.

  --db PATH              SQLite file to read (default ~/.sdf/data/sdf-telemetry.sqlite,
                         the same file sdf serve writes; SDF_DB or --db selects
                         another file; serve.json db is used when those are
                         unset)
  --session ID           only that session
  --json                 machine-readable output
  --all-spans            also print the internal spans the tree hides
  --prices bundled|PATH  price table for computed cost (default: cache, then bundled)
  --repo PATH            git checkout used to link sessions to commits
  --github               ask GitHub whether linked pull requests merged
  --budget PATH          local budget file
  --server URL           read from sdf-server instead of the local store`

const checkHelp = `Runs the case set embedded in the binary against the summary and prints one
line per case. not_checked is reported and is not a failure. No network.

  --cases DIR            run the cases in DIR instead`

const initHelp = `Prints the settings that point an agent at sdf serve. Nothing is written
without --write. Agents: claude-code, codex, pi, qwen, grok.
Init turns the content gates on for claude-code, codex, qwen, and grok.
Pi has no content gate.

  --server URL           alone: save URL as server_url in ~/.sdf/config/client.json,
                         so summary, decision add|link|list|brief, and hook emit
                         use that sdf-server
  --write                write the settings to the agent's file; every file it changes
                         is first backed up to a backup set in ~/.sdf/backups, which
                         sdf rollback undoes; see docs/receiver.md
  --rollback             undo that agent's newest --write that is not rolled back: roll
                         back its whole backup set, git hooks the same command installed
                         included. A file changed since then refuses the command and
                         changes nothing. With no backup set for that agent, use the
                         .sdf-bak files an older sdf left: restore a file from its one
                         plain .sdf-bak, or delete a file init created only while it is
                         still the bytes init wrote and ~/.sdf/init-created.json records
                         that init created it. A matching file with no .sdf-bak and no
                         record, a .sdf-bak.<stamp> sibling, or any file that cannot be
                         identified refuses the whole command and changes nothing. A
                         symlink stays; the file it points at is removed or restored with
                         its original mode
  --install              pi: run pi install npm:pi-otel
  --global               pi: write ~/.pi/agent/settings.json, not the project file
  --check                probe the receiver on --port and --grpc-port, and whether
                         it would accept a write with the token the hooks send
  --host, --port, --grpc-port   receiver address (defaults 127.0.0.1, 4318, 4317)
  --git-hooks            install git hooks in this checkout that record commit SHAs
  --uninstall-git-hooks  remove them
  --db PATH              with --git-hooks or --git-template: the sdf serve store the
                         pre-push decision check reads (see docs/receiver.md)
  --git-template         install the hooks into git's template dir (--set-template-dir sets init.templateDir)
  --uninstall-git-template  remove them (--unset-template-dir clears init.templateDir)`

const pricesHelp = `Fetches the OpenRouter model catalog and caches it for computed cost. This is
the only command that calls the network for prices.

  --url URL              catalog URL (default OpenRouter)
  --out PATH             where to write it (default the sdf cache directory); a file
                         it replaces is backed up first, and sdf rollback puts it back`

const rollbackHelp = `Before a command overwrites, removes, or creates a file, sdf copies the file
into a backup set under ~/.sdf/backups. With no flags, sdf rollback lists the
sets, newest first, with each file and what the command did to it. It never
prints file contents and changes nothing.

  --json                 print the list as JSON
  --last                 roll back the newest set that is not rolled back and
                         is not itself a rollback
  <id>                   roll back that set; name a rollback's id to undo it
  --force                also roll back files that changed after sdf wrote
                         them; their current bytes are kept in the
                         rollback's own set first
  --prune <id>...        delete those sets from ~/.sdf/backups
  --prune --before TIME  delete the sets older than TIME: an RFC3339 time, a
                         duration such as 12h, or days such as 30d

A rollback puts back every file of the set, or none. A file the command
created is removed. A file it overwrote or removed gets its old bytes and
mode back. When a file changed after sdf wrote it, sdf names the file and its
backup copy, changes nothing, and exits 1. A rollback is a backup set too, so
it can be undone. A set is open while its command has not finished. While
that command is still running, --last, a set id, and --prune refuse the set
and name the command. Once the command has stopped, the open set can still
be rolled back. Rolling back ~/.sdf/config/serve.json does not
restart the daemon; run sdf restart. sdf never prunes on its own, and prune
never touches your files.

Exit codes: 0 done, 1 refused or failed, 2 usage error.`

const decisionHelp = `Records decisions and the links between decisions, sessions, commits, and
pull requests in the same SQLite file as sdf serve. add, link, list, and
brief take --server URL to use sdf-server instead.

  add      sdf decision add --id ID --statement TEXT --status hypothesis|decision [--decided-by LOGIN] [--category architecture|policy|product|implementation|operations] [--path GLOB]
  link     sdf decision link --relation REL --from KIND:REF --to KIND:REF [--repo PATH]
  list     sdf decision list [--json] [--session ID] [--category architecture|policy|product|implementation|operations|none]
  graph    sdf decision graph [--json]
  brief    sdf decision brief [--format text|json] [--max-items N] [--max-bytes N]
  check    sdf decision check <action> [--json]
  retract  sdf decision retract --id ID [--reason TEXT]
  confirm  sdf decision confirm --id ID [--db PATH]
  audit    sdf decision audit [--json] [--since RFC3339] [--until RFC3339]
  recall   sdf decision recall [--json] [--since DURATION|RFC3339] [--until RFC3339]
  scope    sdf decision scope --id ID --path GLOB...
  touches  sdf decision touches (--range A..B | --paths -)
  pre-push run by the git pre-push hook: warns about pushed commits with no decision. --mode block does not trust an SDF-Decision trailer or an auto-link the hook stored from one, does not skip a commit the hook never saw, and fails closed when the store or git cannot be read. sdf decision link from the checkout covers that commit. A path match warns and does not block
Run sdf decision <add|link|list|graph|brief|check|retract|audit|recall|scope|touches|pre-push> --help for the flags.`

const auditHelp = `Checks the hash-chained ledger. An older file may still hold an sdf.task/v1
record. Nothing in this release appends a new task record.

  verify Walk the chain and check every entry's hash
  head   Print the hash of the last entry`

const labelHelp = `Stores one set of short analysis tags for a session that is already in the
store. Each text value is at most 64 characters. The command stores only
those values. It does not store prompt or tool text. A later label for the
same session replaces the previous set. Success prints nothing.

  --session ID           session to label (required)
  --variant TEXT         harness variant name
  --harness TEXT         harness fingerprint
  --parent-run ID        parent run that groups phases of one ticket
  --phase TEXT           phase of a multi-session ticket
  --trial N              repeat index of the same task
  --task ID              task the session ran
  --stop-reason TEXT     why the session stopped
  --gate TEXT            gate result, such as pass or fail
  --db PATH              SQLite file (default ~/.sdf/data/sdf-telemetry.sqlite)`

const compareHelp = `Groups labelled sessions by variant, by task and variant, and by parent run.
Costs use the same computed price as sdf summary. merge_outcome stays
unknown until --github. This command does not scan git history for reverts.

  --db PATH              SQLite file to read (default ~/.sdf/data/sdf-telemetry.sqlite)
  --json                 machine-readable output, schema sdf.compare/v1
  --prices bundled|PATH  price table for computed cost (default: cache, then bundled)
  --repo PATH            git checkout used to link sessions to commits
  --github               ask GitHub whether linked pull requests merged`

const revertsHelp = `Reads git history of commits linked to labelled sessions and reports whether
each commit was reverted. The scan runs only when this command is run.

  --repo PATH            git checkout whose history is read (required)
  --db PATH              SQLite file to read (default ~/.sdf/data/sdf-telemetry.sqlite)
  --json                 machine-readable output, schema sdf.reverts/v1`
