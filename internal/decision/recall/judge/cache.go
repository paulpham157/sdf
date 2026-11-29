package judge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Cache stores validated verdicts on disk. The file name is the cache
// key. The API key is not written. A corrupt file is a miss.
type Cache struct {
	Dir string
}

type cacheEntry struct {
	Prompt   string  `json:"prompt"`
	Provider string  `json:"provider"`
	Model    string  `json:"model"`
	Verdict  Verdict `json:"verdict"`
}

// OpenCache uses dir for verdict files. An empty dir disables the cache.
func OpenCache(dir string) (*Cache, error) {
	if strings.TrimSpace(dir) == "" {
		return &Cache{}, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Cache{Dir: dir}, nil
}

func cacheKey(provider, model string, caseJSON []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, PromptVersion)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, SystemPrompt())
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, provider)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, model)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(caseJSON)
	return hex.EncodeToString(h.Sum(nil))
}

func validCacheKey(k string) bool {
	if len(k) != 64 {
		return false
	}
	for _, r := range k {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Get returns a cached verdict. ok is false on a miss or a file that
// does not decode.
func (c *Cache) Get(key string) (Verdict, bool) {
	if c == nil || c.Dir == "" || !validCacheKey(key) {
		return Verdict{}, false
	}
	body, err := os.ReadFile(filepath.Join(c.Dir, key+".json"))
	if err != nil {
		return Verdict{}, false
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	var entry cacheEntry
	if err := dec.Decode(&entry); err != nil {
		return Verdict{}, false
	}
	if entry.Prompt != PromptVersion {
		return Verdict{}, false
	}
	return entry.Verdict, true
}

// Put writes a validated verdict. A nil cache or an empty dir does nothing.
func (c *Cache) Put(key, provider, model string, v Verdict) error {
	if c == nil || c.Dir == "" {
		return nil
	}
	if !validCacheKey(key) {
		return errors.New("judge cache key is not a hash")
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(cacheEntry{
		Prompt: PromptVersion, Provider: provider, Model: model, Verdict: v,
	}, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	tmp, err := os.CreateTemp(c.Dir, "verdict-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	dest := filepath.Join(c.Dir, key+".json")
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("judge cache: %w", err)
	}
	return nil
}
