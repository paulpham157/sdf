package egress

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// RewriteHome replaces the user's home directory with ~ in every string
// of a JSON payload. A payload that is not JSON is an error, because its
// paths cannot be rewritten safely.
func RewriteHome(body []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("egress: trailing data after JSON payload")
	}
	homes := homeDirs()
	if len(homes) == 0 {
		return body, nil
	}
	doc = walk(doc, homes)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// homeDirs is the home directory as given and with symlinks resolved,
// longest first.
func homeDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	home = filepath.Clean(home)
	if filepath.Dir(home) == home {
		return nil
	}
	homes := []string{home}
	if real, err := filepath.EvalSymlinks(home); err == nil && real != home && filepath.Dir(real) != real {
		homes = append(homes, real)
	}
	for _, h := range homes {
		if s := filepath.ToSlash(h); s != h {
			homes = append(homes, s)
		}
	}
	sort.SliceStable(homes, func(i, j int) bool { return len(homes[i]) > len(homes[j]) })
	return homes
}

func walk(v any, homes []string) any {
	switch t := v.(type) {
	case string:
		for _, h := range homes {
			t = replaceHome(t, h)
		}
		return t
	case []any:
		for i, c := range t {
			t[i] = walk(c, homes)
		}
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, c := range t {
			out[walk(k, homes).(string)] = walk(c, homes)
		}
		return out
	}
	return v
}

func replaceHome(s, home string) string {
	if !strings.Contains(s, home) {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, home)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		before, after := s[:i], s[i+len(home):]
		b.WriteString(before)
		if startsPath(before, home) && endsName(after) {
			b.WriteString("~")
		} else {
			b.WriteString(home)
		}
		s = after
	}
}

func startsPath(before, home string) bool {
	if before == "" || strings.HasSuffix(before, "file://") || !strings.HasPrefix(home, "/") {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(before)
	return !nameRune(r) && r != '/' && r != '~'
}

func endsName(after string) bool {
	// Dots that no name character follows end a sentence.
	after = strings.TrimLeft(after, ".")
	if after == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(after)
	return !nameRune(r)
}

func nameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.'
}

// HomeRewriter returns a function that replaces the user's home directory
// with ~ in one string, including the escaped form inside JSON text.
func HomeRewriter() func(string) string {
	homes := homeDirs()
	for _, h := range homes {
		if e := strings.ReplaceAll(h, `\`, `\\`); e != h {
			homes = append([]string{e}, homes...)
		}
	}
	return func(s string) string {
		for _, h := range homes {
			s = replaceHome(s, h)
		}
		return s
	}
}
