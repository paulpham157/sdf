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
// SDF_DB wins. Otherwise serve.json's db, when that file sets one.
// Otherwise the file is ~/.sdf/data/sdf-telemetry.sqlite, the same default
// sdf serve and sdf start use. A sdf-telemetry.sqlite in the current
// directory is not adopted: a cloned repository can ship that file.
// Paths are made absolute so a later command that changes directory still
// names the same file. When the home directory cannot be resolved, the
// name is the current directory's sdf-telemetry.sqlite.
func implicitStorePath() string {
	if v := strings.TrimSpace(os.Getenv("SDF_DB")); v != "" {
		return absDB(v)
	}
	if p, ok := configuredDB(); ok {
		return absDB(p)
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

// configuredDB is serve.json's db when that field is set. A missing or
// unreadable file is not an error: the caller uses the home default.
func configuredDB() (string, bool) {
	home, err := sdfhome.UserHome()
	if err != nil {
		return "", false
	}
	cfgPath, err := sdfhome.ServeConfigPath(home)
	if err != nil {
		return "", false
	}
	cfg, err := loadServeConfig(cfgPath, serveOpts{})
	if err != nil || !cfg.dbSet {
		return "", false
	}
	return cfg.DBPath, true
}

// resolveServeDB applies the serve/start/status default after flags and
// serve.json have been read. An explicit --db is current and is kept.
// SDF_DB overrides serve.json. serve.json overrides the home default.
// The current directory's sdf-telemetry.sqlite is not adopted. The result
// is absolute so the daemon, whose working directory is the home directory,
// opens the file the user named.
func resolveServeDB(current string, fromFlag, fromConfig bool) string {
	if fromFlag {
		return absDB(current)
	}
	if v := strings.TrimSpace(os.Getenv("SDF_DB")); v != "" {
		return absDB(v)
	}
	if fromConfig {
		return absDB(current)
	}
	return absDB(current)
}

func absDB(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return p
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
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
