// Package sdfhome resolves the per-user SDF home under ~/.sdf.
package sdfhome

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	DirName        = ".sdf"
	BinName        = "bin"
	ConfigName     = "config"
	LogName        = "log"
	DataName       = "data"
	BackupsName    = "backups"
	PIDFileName    = "sdf.pid"
	ServeJSONName  = "serve.json"
	FullLogName    = "sdf.log"
	ErrorLogName   = "sdf-error.log"
	DefaultDBName  = "sdf-telemetry.sqlite"
	GitTemplateDir = "git-template"
	// CredentialsName holds the sdf-server client token. It stays in
	// ~/.config/sdf.
	CredentialsName = "credentials"
	BinaryName      = "sdf"
)

// LegacyConfigDir is the pre-home config directory under the user home
// (~/.config/sdf). install migrates known artifacts from here.
func LegacyConfigDir(home string) string {
	return filepath.Join(home, ".config", "sdf")
}

// Dir returns ~/.sdf for home, or an error when home is empty.
func Dir(home string) (string, error) {
	if home == "" {
		return "", errors.New("home directory is unknown")
	}
	return filepath.Join(home, DirName), nil
}

// UserHome returns the process home directory.
func UserHome() (string, error) {
	return os.UserHomeDir()
}

func BinDir(home string) (string, error) {
	root, err := Dir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, BinName), nil
}

func ConfigDir(home string) (string, error) {
	root, err := Dir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ConfigName), nil
}

func LogDir(home string) (string, error) {
	root, err := Dir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, LogName), nil
}

func DataDir(home string) (string, error) {
	root, err := Dir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, DataName), nil
}

func BackupsDir(home string) (string, error) {
	root, err := Dir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, BackupsName), nil
}

func PIDPath(home string) (string, error) {
	root, err := Dir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, PIDFileName), nil
}

func ServeConfigPath(home string) (string, error) {
	cfg, err := ConfigDir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg, ServeJSONName), nil
}

func FullLogPath(home string) (string, error) {
	dir, err := LogDir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, FullLogName), nil
}

func ErrorLogPath(home string) (string, error) {
	dir, err := LogDir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ErrorLogName), nil
}

func DefaultDBPath(home string) (string, error) {
	dir, err := DataDir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, DefaultDBName), nil
}

func ManagedGitTemplate(home string) (string, error) {
	root, err := Dir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, GitTemplateDir), nil
}

func LegacyGitTemplate(home string) string {
	return filepath.Join(LegacyConfigDir(home), GitTemplateDir)
}

func InstalledBinary(home string) (string, error) {
	dir, err := BinDir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, BinaryName), nil
}

// EnsureLayout creates bin, config, log, and data under ~/.sdf.
func EnsureLayout(home string) error {
	for _, fn := range []func(string) (string, error){BinDir, ConfigDir, LogDir, DataDir} {
		dir, err := fn(home)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// MigrateLegacy moves entries from ~/.config/sdf into ~/.sdf when present.
// Existing destination paths are left untouched. Returns human-readable notes.
func MigrateLegacy(home string, stdout io.Writer) error {
	legacy := LegacyConfigDir(home)
	info, err := os.Stat(legacy)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", legacy)
	}
	root, err := Dir(home)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.Name() == CredentialsName {
			continue
		}
		src := filepath.Join(legacy, ent.Name())
		dst := filepath.Join(root, ent.Name())
		if _, err := os.Stat(dst); err == nil {
			fmt.Fprintf(stdout, "kept existing %s (skipped migrate of %s)\n", dst, src)
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			if err := copyPath(src, dst); err != nil {
				return fmt.Errorf("migrate %s: %w", src, err)
			}
			if err := os.RemoveAll(src); err != nil {
				return fmt.Errorf("remove migrated %s: %w", src, err)
			}
		}
		fmt.Fprintf(stdout, "migrated %s -> %s\n", src, dst)
	}
	if empty, err := dirEmpty(legacy); err == nil && empty {
		_ = os.Remove(legacy)
	}
	return nil
}

func dirEmpty(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return len(names) == 0, err
}

func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDir(src, dst)
	}
	return copyFile(src, dst, info.Mode())
}

func copyDir(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if err := copyPath(filepath.Join(src, ent.Name()), filepath.Join(dst, ent.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}
