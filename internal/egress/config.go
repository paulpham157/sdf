// Package egress is the hardened client that sends hook payloads to a
// configured server, which may be on another machine.
package egress

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Config is where hook payloads go and how that server is trusted.
type Config struct {
	ServerURL string `json:"server_url"`
	CAFile    string `json:"ca_file,omitempty"`
	SPKIPin   string `json:"spki_pin,omitempty"`
}

const configLimit = 64 << 10

// ManagedPath is the machine-wide file an administrator controls.
func ManagedPath() string {
	if runtime.GOOS == "windows" {
		return `C:\ProgramData\sdf\client.json`
	}
	return "/etc/sdf/client.json"
}

// Load reads ~/.sdf/config/client.json, then the environment, then the
// machine-wide file. A later source wins for each field it sets. A later
// source that names another server drops the trust set before it. Nothing
// is read relative to the working directory, so a repository cannot
// choose the server. A file that exists but cannot be read is an error.
func Load(getenv func(string) string) (Config, error) {
	var cfg Config
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		user, err := ReadConfig(filepath.Join(home, ".sdf", "config", "client.json"))
		if err != nil {
			return Config{}, err
		}
		cfg.merge(user)
	}
	cfg.merge(Config{
		ServerURL: getenv("SDF_SERVER_URL"),
		CAFile:    getenv("SDF_CA_FILE"),
		SPKIPin:   getenv("SDF_SPKI_PIN"),
	})
	managed, err := readManaged(ManagedPath())
	if err != nil {
		return Config{}, err
	}
	cfg.merge(managed)
	return cfg, nil
}

func (c *Config) merge(next Config) {
	if v := strings.TrimSpace(next.ServerURL); v != "" && v != c.ServerURL {
		c.CAFile, c.SPKIPin = "", ""
	}
	for _, f := range []struct {
		dst *string
		src string
	}{{&c.ServerURL, next.ServerURL}, {&c.CAFile, next.CAFile}, {&c.SPKIPin, next.SPKIPin}} {
		if v := strings.TrimSpace(f.src); v != "" {
			*f.dst = v
		}
	}
}

// ReadConfig reads one config file. A missing or empty file is empty.
func ReadConfig(path string) (Config, error) {
	var cfg Config
	data, err := readLimited(path, configLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return cfg, nil
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// readLimited reads a regular file of at most limit bytes.
func readLimited(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is too large", path)
	}
	return data, nil
}
