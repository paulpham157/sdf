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
	{"serve", "Run the OTLP receiver and the read-only UI at http://127.0.0.1:4320/ (foreground)"},
	{"install", "Create ~/.sdf, copy this binary to ~/.sdf/bin/sdf, migrate ~/.config/sdf"},
	{"start", "Self-daemonize the OTLP receiver (macOS/Linux); logs under ~/.sdf/log/"},
	{"stop", "Stop the sdf daemon recorded in ~/.sdf/sdf.pid"},
	{"status", "Show whether the daemon is running and where PID, DB, and logs live"},
	{"restart", "Stop then start the daemon with the saved or flag config"},
	{"summary", "Print one block per stored session (tokens, cost, tools, outcome)"},
	{"check", "Run the case set embedded in the binary against the summary"},
	{"init", "Print or write an agent's telemetry settings; --check probes the receiver"},
	{"prices", "Refresh the cached OpenRouter price table (the only network call for prices)"},
	{"decision", "Record, link, list, or retract decisions (" + strings.Join(decisionSubcommands(), ", ") + ")"},
	{"audit", "Verify the hash-chained ledger, or print its head"},
	{"task", "Declare a task's acceptance checks, or show a declared task"},
	{"verify", "Warn when the working tree lacks an active decision or a test that fails without the change"},
	{"redact", "Drop stored prompt, response, tool, and error text from a database"},
	{"hook", "On agent stop, remind once per session to record an unrecorded decision"},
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
	b.WriteString("sdf init <agent> --write, restart the agent, and open http://127.0.0.1:4320/\n")
	b.WriteString("or run sdf summary.\n\n")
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

const serveHelp = `Runs the OTLP receiver and, unless --no-ui, the read-only UI. Leave it running
while an agent works; stop it with Ctrl-C.

  --host HOST            OTLP bind host (default 127.0.0.1; keep it on localhost)
  --port PORT            OTLP/HTTP port (default 4318)
  --grpc-port PORT       OTLP/gRPC port (default 4317)
  --db PATH              SQLite file (default ~/.sdf/data/sdf-telemetry.sqlite)
  --ui-addr HOST:PORT    UI address (default 127.0.0.1:4320)
  --no-ui                OTLP ports only
  --otlp-token TOKEN     require Authorization: Bearer TOKEN on OTLP writes
  --otlp-token-file PATH read that token from a file
  --prices, --repo, --github, --budget   as for sdf summary, applied to the UI`

func limitsHelp() string {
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

  --db PATH              SQLite file to read (default sdf-telemetry.sqlite
                         in the current directory; sdf serve and sdf start
                         write ~/.sdf/data/sdf-telemetry.sqlite)
  --session ID           only that session
  --json                 machine-readable output
  --all-spans            also print the internal spans the tree hides
  --prices bundled|PATH  price table for computed cost (default: cache, then bundled)
  --repo PATH            git checkout used to link sessions to commits
  --github               ask GitHub whether linked pull requests merged
  --budget PATH          local budget file`

const checkHelp = `Runs the case set embedded in the binary against the summary and prints one
line per case. not_checked is reported and is not a failure. No network.

  --cases DIR            run the cases in DIR instead`

const initHelp = `Prints the settings that point an agent at sdf serve. Nothing is written
without --write. Agents: claude-code, codex, pi, qwen, grok.

  --write                write the settings to the agent's file (an existing file is
                         copied to a .sdf-bak sibling first); see docs/receiver.md
  --rollback             undo that agent's --write: restore a file from its one plain
                         .sdf-bak, or delete a file init created only while it is still
                         the bytes init wrote and ~/.sdf/init-created.json records that
                         init created it. A matching file with no .sdf-bak and no record
                         is refused. A symlink stays; the file it points at is removed
                         or restored, and the backup sits beside the path you passed
                         (beside the file a Qwen link points at). A restored file keeps
                         its original mode. A .sdf-bak.<stamp> sibling, or any file that
                         cannot be identified, refuses the whole command and changes
                         nothing. Does not uninstall git hooks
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
  --out PATH             where to write it (default the sdf cache directory)`

const decisionHelp = `Records decisions and the links between decisions, sessions, commits, and
pull requests in the same SQLite file as sdf serve.

  add      sdf decision add --id ID --statement TEXT --status hypothesis|decision [--decided-by LOGIN] [--category architecture|policy|product|implementation|operations] [--path GLOB]
  link     sdf decision link --relation REL --from KIND:REF --to KIND:REF [--repo PATH]
  list     sdf decision list [--json] [--session ID] [--category architecture|policy|product|implementation|operations|none]
  graph    sdf decision graph [--json]
  brief    sdf decision brief [--format text|json] [--max-items N] [--max-bytes N]
  check    sdf decision check <action> [--json]
  retract  sdf decision retract --id ID [--reason TEXT]
  audit    sdf decision audit [--json] [--since RFC3339] [--until RFC3339]
  recall   sdf decision recall [--json] [--since DURATION|RFC3339] [--until RFC3339]
  scope    sdf decision scope --id ID --path GLOB...
  touches  sdf decision touches (--range A..B | --paths -)
  pre-push run by the git pre-push hook: warns about pushed commits with no decision, and about changed file names that match an active decision's paths
Run sdf decision <add|link|list|graph|brief|check|retract|audit|recall|scope|touches|pre-push> --help for the flags.`

const auditHelp = `Checks the hash-chained ledger that sdf task declare --ledger and sdf verify
--ledger append to.

  verify Walk the chain and check every entry's hash
  head   Print the hash of the last entry`

const taskHelp = `Declares a task's acceptance checks before an agent runs, or shows one.

  declare  sdf task declare --id ID --check NAME=COMMAND ...
  show     sdf task show ID
Run sdf task declare --help or sdf task show --help for the flags.`
