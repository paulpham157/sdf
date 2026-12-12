package setup

import (
	"fmt"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// setTableBools sets each key of an existing top-level TOML table to on.
// Unrelated keys, comments, and the bytes around an edited value stay.
// A missing key is inserted into the [table] section, into a single-line
// inline table, or as a dotted key, matching how the table is already written.
// The result parses, and each key is the boolean on.
func setTableBools(body []byte, table string, keys []string, on bool) ([]byte, error) {
	has, err := tomlHasKey(body, table)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, fmt.Errorf("no [%s] table", table)
	}
	text := string(body)
	bom := ""
	if strings.HasPrefix(text, "\uFEFF") {
		bom = "\uFEFF"
		text = strings.TrimPrefix(text, bom)
	}
	lines, nl := splitTOMLLines(text)
	edited, err := editTOMLTable(lines, table, keys, on)
	if err != nil {
		return nil, err
	}
	out := bom + strings.Join(edited, nl)
	if err := verifyTableBools(out, table, keys, on); err != nil {
		return nil, err
	}
	return []byte(out), nil
}

func splitTOMLLines(body string) (lines []string, nl string) {
	bare := strings.ReplaceAll(body, "\r\n", "")
	if strings.Contains(body, "\r\n") && !strings.Contains(bare, "\n") {
		return strings.Split(body, "\r\n"), "\r\n"
	}
	return strings.Split(body, "\n"), "\n"
}

func verifyTableBools(text, table string, keys []string, on bool) error {
	var doc map[string]any
	if _, err := toml.Decode(text, &doc); err != nil {
		return fmt.Errorf("result is not valid TOML: %v", err)
	}
	tbl, ok := doc[table].(map[string]any)
	if !ok {
		return fmt.Errorf("result has no [%s] table", table)
	}
	for _, key := range keys {
		got, isBool := tbl[key].(bool)
		if !isBool || got != on {
			return fmt.Errorf("%s.%s is %#v, want %t", table, key, tbl[key], on)
		}
	}
	return nil
}

func editTOMLTable(lines []string, table string, keys []string, on bool) ([]string, error) {
	word := "false"
	if on {
		word = "true"
	}
	exactAt := -1
	inlineAt := -1
	inlineStart, inlineEnd := 0, 0
	firstSub := -1
	lastDotted := -1
	direct := map[string]int{}
	dotted := map[string]int{}
	section := "root"
	inside := multilineLines(lines)

	for i, line := range lines {
		if inside[i] {
			// A line inside a multi-line string or array is content, not a
			// header or an assignment, even when it looks like one.
			continue
		}
		if name, array, ok := tomlHeader(line); ok {
			parts, err := tableParts(name)
			if err != nil {
				return nil, err
			}
			if array && len(parts) >= 1 && parts[0] == table {
				return nil, fmt.Errorf("[%s] is an array of tables; add the keys by hand", table)
			}
			switch {
			case len(parts) == 1 && parts[0] == table:
				section = "exact"
				exactAt = i
			case len(parts) > 1 && parts[0] == table:
				section = "sub"
				if firstSub < 0 {
					firstSub = i
				}
			default:
				section = "other"
			}
			continue
		}
		parts, valStart, valEnd, ok := parseAssignment(line)
		if !ok {
			continue
		}
		if spansLines(line[valStart:valEnd]) {
			return nil, fmt.Errorf("[%s] value spans lines; add the keys by hand", table)
		}
		if section == "exact" && len(parts) == 1 {
			if _, want := indexKey(keys, parts[0]); want {
				direct[parts[0]] = i
			}
		}
		if section == "root" && len(parts) == 1 && parts[0] == table && strings.HasPrefix(strings.TrimSpace(line[valStart:valEnd]), "{") {
			inlineAt = i
			inlineStart, inlineEnd = valStart, valEnd
		}
		// Dotted keys are absolute from the root. A later [table] header
		// would be a second definition, which does not parse, so a file
		// that parses has one form.
		if section == "root" && len(parts) >= 2 && parts[0] == table {
			lastDotted = i
			if len(parts) == 2 {
				if _, want := indexKey(keys, parts[1]); want {
					dotted[parts[1]] = i
				}
			}
		}
	}

	switch {
	case exactAt >= 0:
		for _, at := range direct {
			lines[at] = replaceTOMLValue(lines[at], word)
		}
		var missing []string
		for _, key := range keys {
			if _, ok := direct[key]; !ok {
				missing = append(missing, key+" = "+word)
			}
		}
		if len(missing) == 0 {
			return lines, nil
		}
		// Insert under the header. A key placed after a following
		// [table.sub] would belong to the sub-table.
		return insertLines(lines, exactAt+1, missing), nil
	case inlineAt >= 0:
		updated, err := setInlineBools(lines[inlineAt][inlineStart:inlineEnd], keys, word)
		if err != nil {
			return nil, err
		}
		lines[inlineAt] = lines[inlineAt][:inlineStart] + updated + lines[inlineAt][inlineEnd:]
		return lines, nil
	case len(dotted) > 0 || firstSub >= 0 || lastDotted >= 0:
		for _, at := range dotted {
			lines[at] = replaceTOMLValue(lines[at], word)
		}
		var missing []string
		for _, key := range keys {
			if _, ok := dotted[key]; !ok {
				missing = append(missing, key)
			}
		}
		if len(missing) == 0 {
			return lines, nil
		}
		if firstSub >= 0 && exactAt < 0 && len(dotted) == 0 {
			block := []string{"[" + table + "]"}
			for _, key := range missing {
				block = append(block, key+" = "+word)
			}
			block = append(block, "")
			return insertLines(lines, firstSub, block), nil
		}
		extra := make([]string, len(missing))
		for i, key := range missing {
			extra[i] = table + "." + key + " = " + word
		}
		at := len(lines)
		if lastDotted >= 0 {
			at = lastDotted + 1
		}
		return insertLines(lines, at, extra), nil
	default:
		return nil, fmt.Errorf("cannot find [%s] to edit; add the keys by hand", table)
	}
}

func indexKey(keys []string, key string) (int, bool) {
	for i, k := range keys {
		if k == key {
			return i, true
		}
	}
	return 0, false
}

func insertLines(lines []string, at int, extra []string) []string {
	if at < 0 {
		at = 0
	}
	if at > len(lines) {
		at = len(lines)
	}
	out := make([]string, 0, len(lines)+len(extra))
	out = append(out, lines[:at]...)
	out = append(out, extra...)
	out = append(out, lines[at:]...)
	return out
}

func replaceTOMLValue(line, word string) string {
	_, valStart, valEnd, ok := parseAssignment(line)
	if !ok {
		return line
	}
	if strings.TrimSpace(line[valStart:valEnd]) == word {
		return line
	}
	return line[:valStart] + word + line[valEnd:]
}

func spansLines(value string) bool {
	return strings.Contains(value, "\n") || strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''")
}

func setInlineBools(segment string, keys []string, word string) (string, error) {
	if len(segment) < 2 || segment[0] != '{' || segment[len(segment)-1] != '}' {
		return "", fmt.Errorf("not a single-line inline table")
	}
	found := map[string][2]int{}
	i := 1
	for i < len(segment)-1 {
		for i < len(segment)-1 && (segment[i] == ' ' || segment[i] == '\t' || segment[i] == ',' || segment[i] == '\n') {
			i++
		}
		if i >= len(segment)-1 {
			break
		}
		if segment[i] == '#' {
			for i < len(segment) && segment[i] != '\n' {
				i++
			}
			continue
		}
		part, next, ok := readKeyPart(segment, i)
		if !ok {
			return "", fmt.Errorf("cannot read a key in the inline table")
		}
		i = next
		dotted := false
		for {
			for i < len(segment) && (segment[i] == ' ' || segment[i] == '\t') {
				i++
			}
			if i < len(segment) && segment[i] == '.' {
				dotted = true
				i++
				for i < len(segment) && (segment[i] == ' ' || segment[i] == '\t') {
					i++
				}
				_, n2, ok2 := readKeyPart(segment, i)
				if !ok2 {
					return "", fmt.Errorf("cannot read a key in the inline table")
				}
				i = n2
				continue
			}
			break
		}
		for i < len(segment) && (segment[i] == ' ' || segment[i] == '\t') {
			i++
		}
		if i >= len(segment) || segment[i] != '=' {
			return "", fmt.Errorf("inline table is missing =")
		}
		i++
		for i < len(segment) && (segment[i] == ' ' || segment[i] == '\t') {
			i++
		}
		ve, err := endInlineValue(segment, i)
		if err != nil {
			return "", err
		}
		if !dotted {
			if _, want := indexKey(keys, part); want {
				found[part] = [2]int{i, ve}
			}
		}
		i = ve
	}
	out := segment
	// Replace from the right so earlier offsets stay valid.
	type hit struct {
		start, end int
	}
	var hits []hit
	for _, key := range keys {
		if span, ok := found[key]; ok {
			hits = append(hits, hit{span[0], span[1]})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].start > hits[j].start })
	for i := range hits {
		h := hits[i]
		if strings.TrimSpace(out[h.start:h.end]) == word {
			continue
		}
		out = out[:h.start] + word + out[h.end:]
	}
	var missing []string
	for _, key := range keys {
		if _, ok := found[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	if len(out) < 2 || out[len(out)-1] != '}' {
		return "", fmt.Errorf("inline table lost its closing brace")
	}
	head := out[:len(out)-1]
	if strings.TrimSpace(head[1:]) == "" {
		var b strings.Builder
		b.WriteString("{ ")
		for i, key := range missing {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(key)
			b.WriteString(" = ")
			b.WriteString(word)
		}
		b.WriteString(" }")
		return b.String(), nil
	}
	trimmed := strings.TrimRight(head, " \t")
	if !strings.HasSuffix(trimmed, ",") {
		trimmed += ","
	}
	for _, key := range missing {
		trimmed += " " + key + " = " + word + ","
	}
	trimmed = strings.TrimSuffix(trimmed, ",")
	return trimmed + " }", nil
}

func tomlHeader(line string) (name string, array bool, ok bool) {
	s := strings.TrimSpace(stripTOMLComment(line))
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return "", false, false
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if strings.HasPrefix(inner, "[") && strings.HasSuffix(inner, "]") {
		return strings.TrimSpace(inner[1 : len(inner)-1]), true, true
	}
	return inner, false, true
}

func tableParts(inner string) ([]string, error) {
	var parts []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t') {
			i++
		}
		if i >= len(inner) {
			break
		}
		part, next, ok := readKeyPart(inner, i)
		if !ok {
			return nil, fmt.Errorf("bad table name %q", inner)
		}
		parts = append(parts, part)
		i = next
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t') {
			i++
		}
		if i < len(inner) && inner[i] == '.' {
			i++
			continue
		}
		if i < len(inner) {
			return nil, fmt.Errorf("bad table name %q", inner)
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("bad table name %q", inner)
	}
	return parts, nil
}

func parseAssignment(line string) (parts []string, valStart, valEnd int, ok bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= len(line) || line[i] == '#' || line[i] == '[' {
		return nil, 0, 0, false
	}
	for {
		part, next, good := readKeyPart(line, i)
		if !good {
			return nil, 0, 0, false
		}
		parts = append(parts, part)
		i = next
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i < len(line) && line[i] == '.' {
			i++
			for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
				i++
			}
			continue
		}
		break
	}
	if i >= len(line) || line[i] != '=' {
		return nil, 0, 0, false
	}
	i++
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	end, good := endStatementValue(line, i)
	if !good {
		return nil, 0, 0, false
	}
	return parts, i, end, true
}

func readKeyPart(s string, i int) (string, int, bool) {
	if i >= len(s) {
		return "", i, false
	}
	if s[i] == '"' || s[i] == '\'' {
		end, ok := endSimpleString(s, i)
		if !ok || end < i+2 {
			return "", i, false
		}
		return s[i+1 : end-1], end, true
	}
	j := i
	for j < len(s) {
		c := s[j]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			j++
			continue
		}
		break
	}
	if j == i {
		return "", i, false
	}
	return s[i:j], j, true
}

func endStatementValue(line string, i int) (int, bool) {
	if i >= len(line) {
		return i, true
	}
	switch line[i] {
	case '"', '\'':
		return endSimpleString(line, i)
	case '{', '[':
		return endBracket(line, i)
	default:
		j := i
		for j < len(line) && line[j] != '#' {
			j++
		}
		return i + len(strings.TrimRight(line[i:j], " \t")), true
	}
}

func endInlineValue(s string, i int) (int, error) {
	if i >= len(s) {
		return 0, fmt.Errorf("missing inline value")
	}
	switch s[i] {
	case '"', '\'':
		end, ok := endSimpleString(s, i)
		if !ok {
			return 0, fmt.Errorf("bad string in inline table")
		}
		return end, nil
	case '{', '[':
		end, ok := endBracket(s, i)
		if !ok {
			return 0, fmt.Errorf("unclosed value in inline table")
		}
		return end, nil
	default:
		j := i
		for j < len(s) && s[j] != ',' && s[j] != '}' && s[j] != '#' && s[j] != '\n' {
			j++
		}
		return i + len(strings.TrimRight(s[i:j], " \t")), nil
	}
}

func endSimpleString(s string, i int) (int, bool) {
	if i >= len(s) {
		return i, false
	}
	q := s[i]
	if i+2 < len(s) && s[i+1] == q && s[i+2] == q {
		return i, false
	}
	for i++; i < len(s); i++ {
		if q == '"' && s[i] == '\\' {
			if i+1 >= len(s) {
				return len(s), false
			}
			i++
			continue
		}
		if s[i] == q {
			return i + 1, true
		}
	}
	return len(s), false
}

func endBracket(s string, i int) (int, bool) {
	var stack []byte
	inStr := byte(0)
	for ; i < len(s); i++ {
		if inStr != 0 {
			if s[i] == '\\' && inStr == '"' && i+1 < len(s) {
				i++
				continue
			}
			if s[i] == inStr {
				inStr = 0
			}
			continue
		}
		switch s[i] {
		case '"', '\'':
			if i+2 < len(s) && s[i+1] == s[i] && s[i+2] == s[i] {
				return i, false
			}
			inStr = s[i]
		case '{', '[':
			stack = append(stack, s[i])
		case '}', ']':
			if len(stack) == 0 {
				return i, false
			}
			open := stack[len(stack)-1]
			if (open == '{' && s[i] != '}') || (open == '[' && s[i] != ']') {
				return i, false
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i + 1, true
			}
		}
	}
	return len(s), false
}

func stripTOMLComment(line string) string {
	inStr := byte(0)
	for i := 0; i < len(line); i++ {
		if inStr != 0 {
			if line[i] == '\\' && inStr == '"' && i+1 < len(line) {
				i++
				continue
			}
			if line[i] == inStr {
				inStr = 0
			}
			continue
		}
		if line[i] == '"' || line[i] == '\'' {
			inStr = line[i]
			continue
		}
		if line[i] == '#' {
			return line[:i]
		}
	}
	return line
}

// multilineLines marks each line that begins inside a multi-line basic or
// literal string, or inside an array or inline table that is still open from
// an earlier line. Such a line can hold text that looks like "[telemetry]"
// or "otel_log_user_prompts = false" without being either.
func multilineLines(lines []string) []bool {
	inside := make([]bool, len(lines))
	depth := 0
	ml := byte(0)
	for i, line := range lines {
		inside[i] = depth > 0 || ml != 0
		j := 0
		for j < len(line) {
			if ml != 0 {
				if ml == '"' && line[j] == '\\' {
					j += 2
					continue
				}
				if line[j] == ml && j+2 < len(line)+1 && strings.HasPrefix(line[j:], strings.Repeat(string(ml), 3)) {
					ml = 0
					j += 3
					continue
				}
				j++
				continue
			}
			c := line[j]
			switch {
			case c == '#':
				j = len(line)
			case c == '"' || c == '\'':
				if strings.HasPrefix(line[j:], strings.Repeat(string(c), 3)) {
					ml = c
					j += 3
					continue
				}
				end, ok := endSimpleString(line, j)
				if !ok {
					j = len(line)
					continue
				}
				j = end
			case c == '[' || c == '{':
				depth++
				j++
			case c == ']' || c == '}':
				if depth > 0 {
					depth--
				}
				j++
			default:
				j++
			}
		}
	}
	return inside
}
