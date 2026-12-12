package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/sdfhome"
	"github.com/paulpham157/sdf/internal/ui"
)

// serveOpts holds the serve-equivalent settings shared by sdf serve and
// sdf start. JSON tags match ~/.sdf/config/serve.json.
type serveOpts struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	GRPCPort      int    `json:"grpc_port"`
	DBPath        string `json:"db"`
	UIOn          bool   `json:"ui"`
	UIAddr        string `json:"ui_addr"`
	Prices        string `json:"prices,omitempty"`
	Repo          string `json:"repo,omitempty"`
	GitHub        bool   `json:"github,omitempty"`
	Budget        string `json:"budget,omitempty"`
	OTLPToken     string `json:"otlp_token,omitempty"`
	OTLPTokenFile string `json:"otlp_token_file,omitempty"`
	StoreContent  string `json:"store_content,omitempty"`
	ReadSessions  bool   `json:"read_sessions,omitempty"`

	MaxConns          string `json:"max_conns,omitempty"`
	MaxConnsPerIP     string `json:"max_conns_per_ip,omitempty"`
	MaxConnsPerToken  string `json:"max_conns_per_token,omitempty"`
	MaxBodyBytes      string `json:"max_body_bytes,omitempty"`
	MaxInFlightBytes  string `json:"max_inflight_bytes,omitempty"`
	ReadHeaderTimeout string `json:"read_header_timeout,omitempty"`
	ReadTimeout       string `json:"read_timeout,omitempty"`
	IdleTimeout       string `json:"idle_timeout,omitempty"`

	// Parsing bookkeeping (not persisted).
	dbSet           bool       `json:"-"`
	dbFromFlag      bool       `json:"-"`
	tokenSet        bool       `json:"-"`
	tokenFileSet    bool       `json:"-"`
	contentSet      bool       `json:"-"`
	readSessionsSet bool       `json:"-"`
	writeConfig     bool       `json:"-"`
	limits          limitFlags `json:"-"`
}

func defaultServeOpts(home string) (serveOpts, error) {
	db, err := sdfhome.DefaultDBPath(home)
	if err != nil {
		return serveOpts{}, err
	}
	return serveOpts{
		Host:     "127.0.0.1",
		Port:     4318,
		GRPCPort: 4317,
		DBPath:   db,
		UIOn:     true,
		UIAddr:   ui.DefaultAddr,
	}, nil
}

func loadServeConfig(path string, base serveOpts) (serveOpts, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return base, nil
		}
		return serveOpts{}, err
	}
	var file serveOpts
	if err := json.Unmarshal(body, &file); err != nil {
		return serveOpts{}, fmt.Errorf("parse %s: %w", path, err)
	}
	out := base
	if file.Host != "" {
		out.Host = file.Host
	}
	if file.Port != 0 {
		out.Port = file.Port
	}
	if file.GRPCPort != 0 {
		out.GRPCPort = file.GRPCPort
	}
	if file.DBPath != "" {
		out.DBPath = file.DBPath
		out.dbSet = true
	}
	if raw, err := decodeUIField(body); err == nil {
		out.UIOn = raw
	}
	if file.UIAddr != "" {
		out.UIAddr = file.UIAddr
	}
	out.Prices = file.Prices
	out.Repo = file.Repo
	out.GitHub = file.GitHub
	out.Budget = file.Budget
	if file.OTLPToken != "" {
		out.OTLPToken = file.OTLPToken
		out.tokenSet = true
	}
	if file.OTLPTokenFile != "" {
		out.OTLPTokenFile = file.OTLPTokenFile
		out.tokenFileSet = true
	}
	if file.StoreContent != "" {
		out.StoreContent = file.StoreContent
		out.contentSet = true
	}
	on, present, err := decodeBoolField(body, "read_sessions")
	if err != nil {
		return serveOpts{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if present {
		out.ReadSessions = on
		out.readSessionsSet = true
	}
	out.MaxConns = file.MaxConns
	out.MaxConnsPerIP = file.MaxConnsPerIP
	out.MaxConnsPerToken = file.MaxConnsPerToken
	out.MaxBodyBytes = file.MaxBodyBytes
	out.MaxInFlightBytes = file.MaxInFlightBytes
	out.ReadHeaderTimeout = file.ReadHeaderTimeout
	out.ReadTimeout = file.ReadTimeout
	out.IdleTimeout = file.IdleTimeout
	out.applyLimitStrings()
	return out, nil
}

func decodeUIField(body []byte) (bool, error) {
	on, present, err := decodeBoolField(body, "ui")
	if err != nil {
		return false, err
	}
	if !present {
		return false, fmt.Errorf("ui absent")
	}
	return on, nil
}

func decodeBoolField(body []byte, key string) (value, present bool, err error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return false, false, err
	}
	v, ok := raw[key]
	if !ok {
		return false, false, nil
	}
	var b bool
	if err := json.Unmarshal(v, &b); err != nil {
		return false, true, fmt.Errorf("%s: %w", key, err)
	}
	return b, true, nil
}

func (o *serveOpts) applyLimitStrings() {
	if o.MaxConns != "" {
		o.limits.set("--max-conns", o.MaxConns)
	}
	if o.MaxConnsPerIP != "" {
		o.limits.set("--max-conns-per-ip", o.MaxConnsPerIP)
	}
	if o.MaxConnsPerToken != "" {
		o.limits.set("--max-conns-per-token", o.MaxConnsPerToken)
	}
	if o.MaxBodyBytes != "" {
		o.limits.set("--max-body-bytes", o.MaxBodyBytes)
	}
	if o.MaxInFlightBytes != "" {
		o.limits.set("--max-inflight-bytes", o.MaxInFlightBytes)
	}
	if o.ReadHeaderTimeout != "" {
		o.limits.set("--read-header-timeout", o.ReadHeaderTimeout)
	}
	if o.ReadTimeout != "" {
		o.limits.set("--read-timeout", o.ReadTimeout)
	}
	if o.IdleTimeout != "" {
		o.limits.set("--idle-timeout", o.IdleTimeout)
	}
}

func (o serveOpts) persistable() serveOpts {
	out := o
	out.dbSet = false
	out.dbFromFlag = false
	out.tokenSet = false
	out.tokenFileSet = false
	out.contentSet = false
	out.readSessionsSet = false
	out.writeConfig = false
	out.limits = limitFlags{}
	// Never persist a raw bearer token; keep a file path reference only.
	out.OTLPToken = ""
	if o.limits.maxConnsSet {
		out.MaxConns = o.limits.maxConns
	}
	if o.limits.maxConnsPerIPSet {
		out.MaxConnsPerIP = o.limits.maxConnsPerIP
	}
	if o.limits.maxConnsPerTokenSet {
		out.MaxConnsPerToken = o.limits.maxConnsPerToken
	}
	if o.limits.maxBodySet {
		out.MaxBodyBytes = o.limits.maxBody
	}
	if o.limits.maxInFlightSet {
		out.MaxInFlightBytes = o.limits.maxInFlight
	}
	if o.limits.headerSet {
		out.ReadHeaderTimeout = o.limits.header
	}
	if o.limits.readSet {
		out.ReadTimeout = o.limits.read
	}
	if o.limits.idleSet {
		out.IdleTimeout = o.limits.idle
	}
	return out
}

func writeServeConfig(run *backup.Run, path string, o serveOpts) error {
	body, err := json.MarshalIndent(o.persistable(), "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	// 0o600: serve.json may retain otlp_token_file and other local paths.
	_, err = run.Write(backup.Write{Path: path, Body: body, Mode: 0o600, DirMode: 0o755})
	return err
}

// parseServeArgs fills opts from argv. cmd is the command name for errors
// ("serve" or "start"). When loadConfig is true, missing flags come from
// ~/.sdf/config/serve.json first.
func parseServeArgs(args []string, cmd string, stdout, stderr io.Writer, loadConfig bool) (serveOpts, int) {
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: home directory: %s\n", cmd, err)
		return serveOpts{}, 1
	}
	opts, err := defaultServeOpts(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: %s\n", cmd, err)
		return serveOpts{}, 1
	}
	if loadConfig {
		cfgPath, err := sdfhome.ServeConfigPath(home)
		if err != nil {
			fmt.Fprintf(stderr, "sdf %s: %s\n", cmd, err)
			return serveOpts{}, 1
		}
		opts, err = loadServeConfig(cfgPath, opts)
		if err != nil {
			fmt.Fprintf(stderr, "sdf %s: %s\n", cmd, err)
			return serveOpts{}, 1
		}
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if name, val, ok, err := takeLimitFlag(arg, &i, args); ok {
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: %s\n", cmd, err.Error())
				return serveOpts{}, 2
			}
			opts.limits.set(name, val)
			continue
		}
		switch {
		case arg == "--help" || arg == "-h":
			if cmd == "start" {
				writeStartHelp(stdout)
			} else {
				writeServeHelp(stdout)
			}
			return serveOpts{}, -1 // caller treats as help exit 0
		case arg == "--write-config":
			opts.writeConfig = true
		case arg == "--host":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --host requires a value\n", cmd)
				return serveOpts{}, 2
			}
			opts.Host = v
		case strings.HasPrefix(arg, "--host="):
			opts.Host = strings.TrimPrefix(arg, "--host=")
		case arg == "--port":
			v, ok := take(&i, args)
			n, err := parsePort(v, ok)
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: --port requires a port number (plain decimal, like 4318)\n", cmd)
				return serveOpts{}, 2
			}
			opts.Port = n
		case strings.HasPrefix(arg, "--port="):
			n, err := parsePort(strings.TrimPrefix(arg, "--port="), true)
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: --port requires a port number (plain decimal, like 4318)\n", cmd)
				return serveOpts{}, 2
			}
			opts.Port = n
		case arg == "--grpc-port":
			v, ok := take(&i, args)
			n, err := parsePort(v, ok)
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: --grpc-port requires a port number (plain decimal, like 4318)\n", cmd)
				return serveOpts{}, 2
			}
			opts.GRPCPort = n
		case strings.HasPrefix(arg, "--grpc-port="):
			n, err := parsePort(strings.TrimPrefix(arg, "--grpc-port="), true)
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: --grpc-port requires a port number (plain decimal, like 4318)\n", cmd)
				return serveOpts{}, 2
			}
			opts.GRPCPort = n
		case arg == "--db":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --db requires a value\n", cmd)
				return serveOpts{}, 2
			}
			opts.DBPath, opts.dbSet, opts.dbFromFlag = v, true, true
		case strings.HasPrefix(arg, "--db="):
			opts.DBPath, opts.dbSet, opts.dbFromFlag = strings.TrimPrefix(arg, "--db="), true, true
		case arg == "--no-ui":
			opts.UIOn = false
		case arg == "--ui-addr":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --ui-addr requires HOST:PORT\n", cmd)
				return serveOpts{}, 2
			}
			parsed, err := parseUIAddr(v)
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: --ui-addr requires HOST:PORT\n", cmd)
				return serveOpts{}, 2
			}
			opts.UIAddr = parsed
		case strings.HasPrefix(arg, "--ui-addr="):
			parsed, err := parseUIAddr(strings.TrimPrefix(arg, "--ui-addr="))
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: --ui-addr requires HOST:PORT\n", cmd)
				return serveOpts{}, 2
			}
			opts.UIAddr = parsed
		case arg == "--prices":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --prices requires bundled or a path\n", cmd)
				return serveOpts{}, 2
			}
			opts.Prices = v
		case strings.HasPrefix(arg, "--prices="):
			opts.Prices = strings.TrimPrefix(arg, "--prices=")
		case arg == "--repo":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --repo requires a path\n", cmd)
				return serveOpts{}, 2
			}
			opts.Repo = v
		case strings.HasPrefix(arg, "--repo="):
			opts.Repo = strings.TrimPrefix(arg, "--repo=")
		case arg == "--github":
			opts.GitHub = true
		case arg == "--budget":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --budget requires a path\n", cmd)
				return serveOpts{}, 2
			}
			opts.Budget = v
		case strings.HasPrefix(arg, "--budget="):
			opts.Budget = strings.TrimPrefix(arg, "--budget=")
		case arg == "--otlp-token":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --otlp-token requires a value\n", cmd)
				return serveOpts{}, 2
			}
			opts.OTLPToken, opts.tokenSet = v, true
		case strings.HasPrefix(arg, "--otlp-token="):
			opts.OTLPToken, opts.tokenSet = strings.TrimPrefix(arg, "--otlp-token="), true
		case arg == "--otlp-token-file":
			v, ok := take(&i, args)
			if !ok {
				fmt.Fprintf(stderr, "sdf %s: --otlp-token-file requires a path\n", cmd)
				return serveOpts{}, 2
			}
			opts.OTLPTokenFile, opts.tokenFileSet = v, true
		case strings.HasPrefix(arg, "--otlp-token-file="):
			opts.OTLPTokenFile, opts.tokenFileSet = strings.TrimPrefix(arg, "--otlp-token-file="), true
		case arg == "--store-content":
			opts.StoreContent, opts.contentSet = "all", true
		case strings.HasPrefix(arg, "--store-content="):
			opts.StoreContent, opts.contentSet = strings.TrimPrefix(arg, "--store-content="), true
			if strings.TrimSpace(opts.StoreContent) == "" {
				fmt.Fprintf(stderr, "sdf %s: --store-content= needs all or a list of agents\n", cmd)
				return serveOpts{}, 2
			}
		case arg == "--read-sessions":
			opts.ReadSessions, opts.readSessionsSet = true, true
		case strings.HasPrefix(arg, "--read-sessions="):
			on, err := parseReadSessions(strings.TrimPrefix(arg, "--read-sessions="))
			if err != nil {
				fmt.Fprintf(stderr, "sdf %s: %s\n", cmd, err.Error())
				return serveOpts{}, 2
			}
			opts.ReadSessions, opts.readSessionsSet = on, true
		default:
			unrecognizedArgs(stderr, arg)
			return serveOpts{}, 2
		}
	}
	opts.DBPath = resolveServeDB(opts.DBPath, opts.dbFromFlag, opts.dbSet && !opts.dbFromFlag)
	return opts, 0
}

func writeServeHelp(stdout io.Writer) {
	fmt.Fprintln(stdout, "usage: sdf serve [--host HOST] [--port PORT] [--grpc-port PORT] [--db PATH] [--otlp-token TOKEN | --otlp-token-file PATH] [--no-ui] [--ui-addr HOST:PORT] [--prices bundled|PATH] [--repo PATH] [--github] [--budget PATH] [--store-content[=AGENTS]] [--read-sessions]")
	fmt.Fprintln(stdout, "       sdf serve [--max-conns N] [--max-conns-per-ip N] [--max-conns-per-token N] [--max-body-bytes N] [--max-inflight-bytes N] [--read-header-timeout DUR] [--read-timeout DUR] [--idle-timeout DUR]")
	fmt.Fprintln(stdout, "UI default: "+ui.DefaultAddr+" (localhost only; --host does not change it)")
	fmt.Fprintln(stdout, "Prompt, response, tool, and error text is dropped before storing, for every agent. --store-content (or SDF_STORE_CONTENT=1) keeps it; --store-content=qwen,claude-code (or SDF_STORE_CONTENT=qwen,claude-code) keeps it for those agents only.")
	fmt.Fprintln(stdout, "--read-sessions (or SDF_READ_SESSIONS=1) records the agent, repo, branch, path, and time of a local tool write. It does not store prompt text, and it does not turn on --store-content. Default off.")
	fmt.Fprintln(stdout, "Optional OTLP token: --otlp-token TOKEN, --otlp-token-file PATH, SDF_OTLP_TOKEN, or SDF_OTLP_TOKEN_FILE. Unset leaves the receiver open.")
	fmt.Fprintln(stdout, limitsHelp())
	fmt.Fprintln(stdout, "")
	fmt.Fprintln(stdout, serveHelp)
}

func writeStartHelp(stdout io.Writer) {
	fmt.Fprintln(stdout, "usage: sdf start [serve flags...] [--write-config]")
	fmt.Fprintln(stdout, "Detach and run the OTLP receiver in daemon mode on macOS and Linux.")
	fmt.Fprintln(stdout, "Reads ~/.sdf/config/serve.json when present. Flags override the file.")
	fmt.Fprintln(stdout, "--write-config writes the effective settings back to serve.json. The file it")
	fmt.Fprintln(stdout, "replaces is backed up first; sdf rollback puts it back.")
	fmt.Fprintln(stdout, "Logs go to ~/.sdf/log/sdf.log and ~/.sdf/log/sdf-error.log.")
	fmt.Fprintln(stdout, "Fails if a live daemon is already recorded in ~/.sdf/sdf.pid.")
	fmt.Fprintln(stdout, "Windows: not supported.")
	fmt.Fprintln(stdout, "")
	fmt.Fprintln(stdout, "Serve flags match sdf serve (host, ports, db, token, UI, limits, prices, repo, github, budget, store-content, read-sessions).")
}

// daemonChild is the argv and environment of the re-exec'd __daemon.
// A token passed with --otlp-token is given to the child as SDF_OTLP_TOKEN
// and is not placed on the command line, so /proc/pid/cmdline and ps do not
// show it. SDF_OTLP_TOKEN_FILE is dropped in that case: the child would
// refuse to start if both variables were set. --otlp-token-file stays a
// path on argv; the file contents are not copied onto the command line.
func daemonChild(opts serveOpts, base []string) (args []string, env []string) {
	args = append([]string{"__daemon"}, opts.argv()...)
	env = append([]string{}, base...)
	if !opts.tokenSet {
		return args, env
	}
	env = replaceEnv(env, "SDF_OTLP_TOKEN", opts.OTLPToken)
	env = dropEnv(env, "SDF_OTLP_TOKEN_FILE")
	return args, env
}

func replaceEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, item := range env {
		if strings.HasPrefix(item, prefix) || item == key {
			continue
		}
		out = append(out, item)
	}
	return append(out, prefix+value)
}

func dropEnv(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, item := range env {
		if strings.HasPrefix(item, prefix) || item == key {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (o serveOpts) argv() []string {
	var args []string
	args = append(args, "--host", o.Host)
	args = append(args, "--port", strconv.Itoa(o.Port))
	args = append(args, "--grpc-port", strconv.Itoa(o.GRPCPort))
	args = append(args, "--db", o.DBPath)
	if !o.UIOn {
		args = append(args, "--no-ui")
	} else {
		args = append(args, "--ui-addr", o.UIAddr)
	}
	if o.Prices != "" {
		args = append(args, "--prices", o.Prices)
	}
	if o.Repo != "" {
		args = append(args, "--repo", o.Repo)
	}
	if o.GitHub {
		args = append(args, "--github")
	}
	if o.Budget != "" {
		args = append(args, "--budget", o.Budget)
	}
	if o.tokenFileSet {
		args = append(args, "--otlp-token-file", o.OTLPTokenFile)
	}
	if o.contentSet {
		if o.StoreContent == "all" {
			args = append(args, "--store-content")
		} else {
			args = append(args, "--store-content="+o.StoreContent)
		}
	}
	if o.readSessionsSet {
		if o.ReadSessions {
			args = append(args, "--read-sessions")
		} else {
			args = append(args, "--read-sessions=0")
		}
	}
	if o.limits.maxConnsSet {
		args = append(args, "--max-conns", o.limits.maxConns)
	}
	if o.limits.maxConnsPerIPSet {
		args = append(args, "--max-conns-per-ip", o.limits.maxConnsPerIP)
	}
	if o.limits.maxConnsPerTokenSet {
		args = append(args, "--max-conns-per-token", o.limits.maxConnsPerToken)
	}
	if o.limits.maxBodySet {
		args = append(args, "--max-body-bytes", o.limits.maxBody)
	}
	if o.limits.maxInFlightSet {
		args = append(args, "--max-inflight-bytes", o.limits.maxInFlight)
	}
	if o.limits.headerSet {
		args = append(args, "--read-header-timeout", o.limits.header)
	}
	if o.limits.readSet {
		args = append(args, "--read-timeout", o.limits.read)
	}
	if o.limits.idleSet {
		args = append(args, "--idle-timeout", o.limits.idle)
	}
	return args
}
