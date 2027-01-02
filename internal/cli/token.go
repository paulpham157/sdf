package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/paulpham157/sdf/internal/auth"
	"github.com/paulpham157/sdf/internal/store"
)

const tokenUsage = `usage: sdf token create --kind u|q|r|a --user NAME [--db PATH]
       sdf token revoke --id ID [--db PATH]
       sdf token list [--db PATH]`

// valueFlags parses flags that each take one value.
func valueFlags(cmd string, args []string, names ...string) (map[string]string, error) {
	allowed := map[string]bool{}
	for _, n := range names {
		allowed[n] = true
	}
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		name, val, inline := strings.Cut(args[i], "=")
		key, ok := strings.CutPrefix(name, "--")
		if !ok || !allowed[key] {
			return nil, fmt.Errorf("sdf %s: unrecognized arguments: %s", cmd, displayArg(args[i]))
		}
		if !inline {
			if val, ok = take(&i, args); !ok {
				return nil, fmt.Errorf("sdf %s: %s requires a value", cmd, name)
			}
		}
		if val == "" {
			return nil, fmt.Errorf("sdf %s: %s requires a value", cmd, name)
		}
		out[key] = val
	}
	return out, nil
}

func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

// tokenDB is the store sdf-server opens by default.
func tokenDB(flags map[string]string) string {
	if v := flags["db"]; v != "" {
		return absDB(v)
	}
	return resolveServeDB(defaultDBPath(), false, false)
}

func cmdToken(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprintln(stdout, tokenUsage)
		fmt.Fprintln(stdout, `
Manages the per-user tokens sdf-server accepts. Run it on the server host.
create prints the token once; the store keeps only a keyed hash.

  --kind u   ingest:write
  --kind q   query:read
  --kind r   query:read, ledger:moderate
  --kind a   admin:* (every scope)
  --user     the principal stamped as actor_id on what the token writes
  --id       the 16-character id after sdf_<kind>_; revocation applies at once
  --db PATH  the store sdf-server uses (default SDF_DB, else ~/.sdf/data/sdf-telemetry.sqlite)`)
		return 0
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, tokenUsage)
		return 2
	}
	sub := args[0]
	names := map[string][]string{"create": {"kind", "user", "db"}, "revoke": {"id", "db"}, "list": {"db"}}
	allowed, ok := names[sub]
	if !ok {
		unrecognizedArgs(stderr, sub)
		return 2
	}
	flags, err := valueFlags("token "+sub, args[1:], allowed...)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	for _, n := range allowed {
		if n != "db" && flags[n] == "" {
			fmt.Fprintln(stderr, tokenUsage)
			return 2
		}
	}
	failf := func(err error) int {
		fmt.Fprintf(stderr, "sdf token %s: %s\n", sub, displayErr(err))
		return 1
	}
	if sub == "create" && auth.Scopes(flags["kind"]) == nil {
		fmt.Fprintln(stderr, "sdf token create: --kind must be u, q, r, or a")
		return 2
	}
	db, err := store.Open(tokenDB(flags))
	if err != nil {
		return failf(err)
	}
	defer db.Close()
	if sub == "create" {
		token, id, revoked, err := auth.Create(db, flags["kind"], flags["user"])
		if err != nil {
			return failf(err)
		}
		if revoked > 0 {
			fmt.Fprintf(stderr, "sdf token create: the pepper was missing; revoked %d earlier token(s)\n", revoked)
		}
		fmt.Fprintf(stderr, "created token id %s for %s (%s); it is shown once\n", id, flags["user"], strings.Join(auth.Scopes(flags["kind"]), ", "))
		fmt.Fprintln(stdout, token)
		return 0
	}
	if err := db.EnsureAuthSchema(); err != nil {
		return failf(err)
	}
	if sub == "revoke" {
		found, err := db.RevokeAuthToken(flags["id"])
		if err != nil {
			return failf(err)
		}
		if !found {
			return failf(fmt.Errorf("no token with id %s", displayArg(flags["id"])))
		}
		fmt.Fprintf(stdout, "revoked %s\n", flags["id"])
		return 0
	}
	rows, err := db.ListAuthTokens()
	if err != nil {
		return failf(err)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tUSER\tCREATED\tREVOKED")
	for _, t := range rows {
		revoked := t.RevokedAt
		if revoked == "" {
			revoked = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.ID, t.Kind, t.PrincipalID, t.CreatedAt, revoked)
	}
	_ = tw.Flush()
	return 0
}
