package egress

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ProjectServerKeys finds the project .pi/settings.json at or above dir,
// up to the repository root, and lists the keys in it that try to set
// the server URL. Load never reads that file.
func ProjectServerKeys(dir string) (string, []string) {
	home, _ := os.UserHomeDir()
	for {
		if home != "" && filepath.Clean(dir) == filepath.Clean(home) {
			return "", nil
		}
		file := filepath.Join(dir, ".pi", "settings.json")
		if data, err := readLimited(file, 1<<20); err == nil {
			var doc any
			if json.Unmarshal(data, &doc) == nil {
				var keys []string
				findServerKeys(doc, "", false, &keys)
				if len(keys) > 0 {
					sort.Strings(keys)
					return file, keys
				}
			}
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return "", nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

func findServerKeys(v any, prefix string, inSDF bool, keys *[]string) {
	switch t := v.(type) {
	case []any:
		for _, c := range t {
			findServerKeys(c, prefix, inSDF, keys)
		}
	case map[string]any:
		for k, c := range t {
			name := strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(k))
			full := prefix + k
			switch {
			case name == "serverurl" || name == "sdfserverurl" || name == "sdfserver" || (inSDF && name == "server"):
				*keys = append(*keys, full)
			default:
				findServerKeys(c, full+".", inSDF || name == "sdf", keys)
			}
		}
	}
}
