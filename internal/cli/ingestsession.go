package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulpham157/sdf/internal/sessionread"
	"github.com/paulpham157/sdf/internal/store"
)

func cmdIngestSession(args []string, stdout, stderr io.Writer) int {
	dir := ""
	dbPath := implicitStorePath()
	dbSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(stdout, "usage: sdf ingest-session --path DIR [--db PATH]")
			fmt.Fprintln(stdout, "Reads reasoning blocks from a copied Grok session folder (session.sqlite")
			fmt.Fprintln(stdout, "and meta.json) and stores them. A second run stores nothing new.")
			fmt.Fprintln(stdout, "The folder is opened read-only. sdf does not write beside session.sqlite.")
			return 0
		case arg == "--path":
			v, ok := take(&i, args)
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf ingest-session: --path requires a directory")
				return 2
			}
			dir = v
		case strings.HasPrefix(arg, "--path="):
			dir = strings.TrimPrefix(arg, "--path=")
		case arg == "--db":
			v, ok := take(&i, args)
			if !ok || v == "" {
				fmt.Fprintln(stderr, "sdf ingest-session: --db requires a path")
				return 2
			}
			dbPath, dbSet = v, true
		case strings.HasPrefix(arg, "--db="):
			dbPath, dbSet = strings.TrimPrefix(arg, "--db="), true
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if dir == "" {
		fmt.Fprintln(stderr, "sdf ingest-session: --path DIR is required")
		return 2
	}
	info, err := os.Stat(dir)
	if err != nil {
		fmt.Fprintf(stderr, "sdf ingest-session: %s\n", displayErr(err))
		return 1
	}
	if !info.IsDir() {
		fmt.Fprintf(stderr, "sdf ingest-session: %s is not a directory\n", displayPath(dir))
		return 2
	}
	sqlitePath := filepath.Join(dir, "session.sqlite")
	if _, err := os.Stat(sqlitePath); err != nil {
		fmt.Fprintf(stderr, "sdf ingest-session: %s\n", displayErr(err))
		return 1
	}
	blocks, err := sessionread.ReadSessionDir(dir)
	if err != nil {
		fmt.Fprintf(stderr, "sdf ingest-session: skip %s: %s\n", sqlitePath, displayErr(err))
		return 1
	}
	if dbSet {
		dbPath = absDB(dbPath)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf ingest-session: %s\n", displayErr(err))
		return 1
	}
	defer db.Close()
	if err := storeReasoning(db, blocks); err != nil {
		fmt.Fprintf(stderr, "sdf ingest-session: %s\n", displayErr(err))
		return 1
	}
	fmt.Fprintf(stdout, "stored reasoning from %s\n", displayPath(dir))
	return 0
}
