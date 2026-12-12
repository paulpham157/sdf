package cli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/paulpham157/sdf/internal/sdfhome"
	"github.com/paulpham157/sdf/internal/store"
)

// implicitStorePath is the SQLite file a command uses when --db is absent.
//
// SDF_DB wins. Otherwise an existing regular file named sdf-telemetry.sqlite
// in the current directory is used, which is how a checkout that already
// has that file keeps working. Otherwise the file is
// ~/.sdf/data/sdf-telemetry.sqlite, the same default sdf serve and sdf start
// use. When the home directory cannot be resolved, the name is the current
// directory's sdf-telemetry.sqlite.
func implicitStorePath() string {
	if v := strings.TrimSpace(os.Getenv("SDF_DB")); v != "" {
		return v
	}
	if p, ok := existingCwdStore(); ok {
		return p
	}
	home, err := sdfhome.UserHome()
	if err != nil {
		return sdfhome.DefaultDBName
	}
	p, err := sdfhome.DefaultDBPath(home)
	if err != nil {
		return sdfhome.DefaultDBName
	}
	return p
}

// existingCwdStore reports the current directory's sdf-telemetry.sqlite when
// that path is a regular file.
func existingCwdStore() (string, bool) {
	info, err := os.Stat(sdfhome.DefaultDBName)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return sdfhome.DefaultDBName, true
}

// resolveServeDB applies the serve/start/status default after flags and
// serve.json have been read. An explicit --db is current and is kept.
// SDF_DB overrides serve.json. serve.json overrides the implicit default.
// The implicit default is an existing cwd file, otherwise current, which
// defaultServeOpts set to ~/.sdf/data/sdf-telemetry.sqlite.
func resolveServeDB(current string, fromFlag, fromConfig bool) string {
	if fromFlag {
		return current
	}
	if v := strings.TrimSpace(os.Getenv("SDF_DB")); v != "" {
		return v
	}
	if fromConfig {
		return current
	}
	if p, ok := existingCwdStore(); ok {
		return p
	}
	return current
}

// readOnlyPath is the path a read command should open. A path the user named
// with --db or SDF_DB is opened as given, so a missing directory is still an
// error. The implicit default, when its parent does not exist yet, is an
// empty store: the command does not create ~/.sdf/data.
func readOnlyPath(path string) string {
	if strings.TrimSpace(os.Getenv("SDF_DB")) != "" {
		return path
	}
	if path != implicitStorePath() {
		return path
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil || !info.IsDir() {
		return ":memory:"
	}
	return path
}

func openReadOnly(path string) (*store.Store, error) {
	return store.OpenReadOnly(readOnlyPath(path))
}

func openReadOnlyBusy(path string, busyMS int) (*store.Store, error) {
	return store.OpenReadOnlyBusy(readOnlyPath(path), busyMS)
}
