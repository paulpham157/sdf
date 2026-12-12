package brief

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// constraintsFile is the repository path a CODEOWNERS rule must cover
// alone before a sentence in that file is a constraint.
const constraintsFile = "CONSTRAINTS.md"

// FileSentences returns the constraint sentences in a CONSTRAINTS.md body,
// in file order. A sentence is one line after trailing spaces are removed.
// A blank line is skipped. A line whose first non-space character is '#'
// is skipped, so the heading is not a sentence. One leading list marker
// ("- ", "* ", "+ ", or "N. ") is removed when present. Lines are not joined.
func FileSentences(body string) []string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, " \t")
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" || trimmed[0] == '#' {
			continue
		}
		line = stripListMarker(trimmed)
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// stripListMarker removes one leading "- ", "* ", "+ ", or "N. " marker.
func stripListMarker(line string) string {
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ ") {
		return line[2:]
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i > 0 && i+2 <= len(line) && line[i] == '.' && line[i+1] == ' ' {
		return line[i+2:]
	}
	return line
}

// CoversConstraintsFile reports whether the last CODEOWNERS pattern that
// matches CONSTRAINTS.md names that file alone. "/CONSTRAINTS.md" and
// "CONSTRAINTS.md" qualify. A later pattern that also matches other files
// does not. Lines that are blank or whose first non-space character is
// '#' are ignored. A pattern with no owner does not match.
func CoversConstraintsFile(body string) bool {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	var last string
	var matched bool
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" || strings.TrimLeft(line, " \t")[0] == '#' {
			continue
		}
		pattern, owners := splitCodeowners(line)
		if pattern == "" || owners == "" {
			continue
		}
		if patternMatchesConstraints(pattern) {
			last = pattern
			matched = true
		}
	}
	if !matched {
		return false
	}
	return patternIsFileAlone(last)
}

func splitCodeowners(line string) (pattern, owners string) {
	line = strings.TrimLeft(line, " \t")
	var b strings.Builder
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			b.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			b.WriteByte(c)
			continue
		}
		if c == ' ' || c == '\t' {
			rest := strings.TrimLeft(line[i:], " \t")
			return b.String(), rest
		}
		b.WriteByte(c)
	}
	if escaped {
		return "", ""
	}
	return b.String(), ""
}

// patternMatchesConstraints reports whether pattern matches the path
// CONSTRAINTS.md. The recognized forms are an exact file name, a leading
// slash, a directory prefix ending in /, and the globs *, ?, and **.
func patternMatchesConstraints(pattern string) bool {
	pattern = strings.TrimRight(pattern, " \t")
	if pattern == "" {
		return false
	}
	return codeownersMatch(pattern, constraintsFile)
}

// patternIsFileAlone reports whether pattern can match a file other than
// CONSTRAINTS.md. A qualifying pattern is exactly "CONSTRAINTS.md" or
// "/CONSTRAINTS.md".
func patternIsFileAlone(pattern string) bool {
	return pattern == constraintsFile || pattern == "/"+constraintsFile
}

// codeownersMatch applies a small subset of GitHub CODEOWNERS patterns.
// ** crosses directories. * and ? do not. A pattern with no slash is
// matched against the base name. A pattern that ends in / is a directory
// prefix. A leading / anchors at the repository root.
func codeownersMatch(pattern, path string) bool {
	if strings.HasSuffix(pattern, "/") {
		dir := strings.TrimSuffix(pattern, "/")
		dir = strings.TrimPrefix(dir, "/")
		if dir == "" {
			return true
		}
		return path == dir || strings.HasPrefix(path, dir+"/")
	}
	anchored := strings.HasPrefix(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if !anchored && !strings.Contains(pattern, "/") {
		base := path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			base = path[i+1:]
		}
		return globMatch(pattern, base)
	}
	return globMatch(pattern, path)
}

func globMatch(pattern, path string) bool {
	return globHere(pattern, path)
}

func globHere(pattern, path string) bool {
	for {
		if pattern == "" {
			return path == ""
		}
		if strings.HasPrefix(pattern, "**") {
			rest := strings.TrimPrefix(pattern, "**")
			rest = strings.TrimPrefix(rest, "/")
			if rest == "" {
				return true
			}
			if globHere(rest, path) {
				return true
			}
			for i := 0; i < len(path); i++ {
				if path[i] == '/' && globHere(rest, path[i+1:]) {
					return true
				}
			}
			return false
		}
		if pattern[0] == '*' {
			rest := pattern[1:]
			for i := 0; i <= len(path); i++ {
				if i > 0 && path[i-1] == '/' {
					break
				}
				if globHere(rest, path[i:]) {
					return true
				}
			}
			return false
		}
		if path == "" {
			return false
		}
		if pattern[0] == '?' {
			if path[0] == '/' {
				return false
			}
			pattern = pattern[1:]
			path = path[1:]
			continue
		}
		if pattern[0] != path[0] {
			return false
		}
		pattern = pattern[1:]
		path = path[1:]
	}
}

// FormatTextWithConstraints prints file constraints, then the store brief.
// The constraints section is the heading "# constraints" and one sentence
// per line, in file order. A sentence is Go-quoted only when it contains
// a control character or a newline. An empty constraints list leaves the
// store text unchanged.
func FormatTextWithConstraints(sentences []string, r Result) string {
	store := FormatText(r)
	section := formatConstraintsText(sentences)
	if section == "" {
		return store
	}
	if store == "" {
		return section
	}
	return section + store
}

func formatConstraintsText(sentences []string) string {
	if len(sentences) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# constraints\n")
	for _, s := range sentences {
		b.WriteString(quoteConstraint(s))
		b.WriteByte('\n')
	}
	return b.String()
}

// FitSentences keeps file sentences in order until adding one would make
// render exceed maxBytes. The heading is included only when at least one
// sentence fits. A sentence that does not fit is skipped, and a later
// shorter sentence can still be kept. maxBytes below 0 means no byte cap.
// render is the same function the store trim uses, so text and JSON share
// one budget. The returned byte count is len(render) of the kept sentences
// with an empty store result.
func FitSentences(sentences []string, maxBytes int, render func(Result) []byte) (kept []string, used int) {
	if maxBytes == 0 || len(sentences) == 0 || render == nil {
		return nil, 0
	}
	for _, s := range sentences {
		next := append(append([]string(nil), kept...), s)
		n := len(render(Result{Constraints: next}))
		if maxBytes >= 0 && n > maxBytes {
			continue
		}
		kept = next
		used = n
	}
	if len(kept) == 0 {
		return nil, 0
	}
	return kept, used
}

// quoteConstraint quotes s with strconv.Quote only when s contains a
// control character or a newline. A leading quote is left as written.
func quoteConstraint(s string) string {
	if strings.Contains(s, "\n") || strings.IndexFunc(s, unicode.IsControl) >= 0 || !utf8.ValidString(s) {
		return strconv.Quote(s)
	}
	return s
}
