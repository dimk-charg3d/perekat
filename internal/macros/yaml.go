package macros

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DecodeYAML reads the block-style YAML subset a macro document needs:
// mappings, sequences, quoted and plain scalars, comments, booleans, integers
// and null. It is not a general YAML implementation; flow collections and
// anchors are refused by being read as plain strings, which then fails the
// macro's own validation.
func DecodeYAML(data []byte) (Macro, error) {
	v, err := parseYAML(string(data))
	if err != nil {
		return Macro{}, err
	}
	if v == nil {
		return Macro{}, errors.New("yaml: the document is empty")
	}
	if _, ok := v.(map[string]any); !ok {
		return Macro{}, errors.New("yaml: the document must be a mapping")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return Macro{}, fmt.Errorf("yaml: %w", err)
	}
	var m Macro
	if err := json.Unmarshal(raw, &m); err != nil {
		return Macro{}, fmt.Errorf("yaml: %w", err)
	}
	if err := m.Validate(); err != nil {
		return Macro{}, err
	}
	return m, nil
}

// yamlLine is one meaningful line: its indentation, its text and where it was.
type yamlLine struct {
	indent int
	text   string
	num    int
}

// yamlLines drops blank lines, comments and document markers.
func yamlLines(src string) ([]yamlLine, error) {
	src = strings.TrimPrefix(src, "\ufeff")
	var out []yamlLine
	for i, raw := range strings.Split(src, "\n") {
		raw = strings.TrimRight(raw, " \t\r")
		if strings.TrimSpace(raw) == "" {
			continue
		}
		indent := 0
		for indent < len(raw) && raw[indent] == ' ' {
			indent++
		}
		if indent < len(raw) && raw[indent] == '\t' {
			return nil, fmt.Errorf("line %d: tabs cannot indent YAML, use spaces", i+1)
		}
		text := stripYAMLComment(raw[indent:])
		text = strings.TrimRight(text, " ")
		if text == "" || text == "---" || text == "..." {
			continue
		}
		out = append(out, yamlLine{indent: indent, text: text, num: i + 1})
	}
	return out, nil
}

// stripYAMLComment cuts " # ..." outside quotes.
func stripYAMLComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			} else if quote == '"' && c == '\\' {
				i++
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
			return s[:i]
		}
	}
	return s
}

type yamlParser struct {
	lines []yamlLine
	i     int
}

func parseYAML(src string) (any, error) {
	lines, err := yamlLines(src)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, nil
	}
	p := &yamlParser{lines: lines}
	v, err := p.parseNode(lines[0].indent)
	if err != nil {
		return nil, err
	}
	if p.i < len(p.lines) {
		l := p.lines[p.i]
		return nil, fmt.Errorf("line %d: unexpected indentation", l.num)
	}
	return v, nil
}

func (p *yamlParser) parseNode(indent int) (any, error) {
	if p.i >= len(p.lines) {
		return nil, nil
	}
	line := p.lines[p.i]
	if line.indent < indent {
		return nil, nil
	}
	if isSeqItem(line.text) {
		return p.parseSeq(indent)
	}
	return p.parseMap(indent)
}

func isSeqItem(s string) bool {
	return s == "-" || strings.HasPrefix(s, "- ")
}

func (p *yamlParser) parseMap(indent int) (any, error) {
	m := map[string]any{}
	for p.i < len(p.lines) {
		line := p.lines[p.i]
		if line.indent < indent {
			break
		}
		if line.indent > indent {
			return nil, fmt.Errorf("line %d: unexpected indentation", line.num)
		}
		if isSeqItem(line.text) {
			break
		}
		key, rest, ok := splitYAMLKey(line.text)
		if !ok {
			return nil, fmt.Errorf("line %d: %q is not a \"key: value\" pair", line.num, line.text)
		}
		key, err := yamlKey(key)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line.num, err)
		}
		p.i++
		if rest != "" {
			value, err := yamlScalar(rest)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", line.num, err)
			}
			m[key] = value
			continue
		}
		if p.i < len(p.lines) && p.lines[p.i].indent > indent {
			value, err := p.parseNode(p.lines[p.i].indent)
			if err != nil {
				return nil, err
			}
			m[key] = value
		} else {
			m[key] = nil
		}
	}
	return m, nil
}

func (p *yamlParser) parseSeq(indent int) (any, error) {
	out := []any{}
	for p.i < len(p.lines) {
		line := p.lines[p.i]
		if line.indent < indent {
			break
		}
		if line.indent > indent {
			return nil, fmt.Errorf("line %d: unexpected indentation", line.num)
		}
		if !isSeqItem(line.text) {
			break
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line.text, "-"))
		p.i++
		switch {
		case rest == "":
			if p.i < len(p.lines) && p.lines[p.i].indent > indent {
				value, err := p.parseNode(p.lines[p.i].indent)
				if err != nil {
					return nil, err
				}
				out = append(out, value)
			} else {
				out = append(out, nil)
			}
		case isMappingStart(rest):
			// "- key: value" starts a mapping at the column of "key".
			itemIndent := indent + 2
			item := yamlLine{indent: itemIndent, text: rest, num: line.num}
			p.lines = append(p.lines[:p.i], append([]yamlLine{item}, p.lines[p.i:]...)...)
			value, err := p.parseMap(itemIndent)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		default:
			value, err := yamlScalar(rest)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", line.num, err)
			}
			out = append(out, value)
		}
	}
	return out, nil
}

// isMappingStart reports whether s looks like "key: ...".
func isMappingStart(s string) bool {
	_, _, ok := splitYAMLKey(s)
	return ok
}

// splitYAMLKey finds the colon that ends a key, outside quotes.
func splitYAMLKey(s string) (key, rest string, ok bool) {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if quote == '"' && c == '\\' {
				i++
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ':':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", "", false
}

func yamlKey(s string) (string, error) {
	v, err := yamlScalar(s)
	if err != nil {
		return "", err
	}
	key, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("key %q must be a string", s)
	}
	return key, nil
}

// yamlScalar reads one scalar: quoted string, boolean, null or number, else
// the plain text.
func yamlScalar(s string) (any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if s[0] == '"' {
		if len(s) < 2 || s[len(s)-1] != '"' {
			return nil, fmt.Errorf("unterminated quoted string %q", s)
		}
		v, err := strconv.Unquote(s)
		if err != nil {
			return nil, fmt.Errorf("bad quoted string %q: %w", s, err)
		}
		return v, nil
	}
	if s[0] == '\'' {
		if len(s) < 2 || s[len(s)-1] != '\'' {
			return nil, fmt.Errorf("unterminated quoted string %q", s)
		}
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), nil
	}
	switch strings.ToLower(s) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null", "~":
		return nil, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, nil
	}
	return s, nil
}

// EncodeYAML writes a macro in the same block style DecodeYAML reads.
func EncodeYAML(m Macro) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	var b strings.Builder
	writeYAMLString(&b, 0, "name", m.Name)
	if m.Description != "" {
		writeYAMLString(&b, 0, "description", m.Description)
	}
	if m.Device != "" {
		writeYAMLString(&b, 0, "device", m.Device)
	}
	if m.Repeat != 0 {
		fmt.Fprintf(&b, "repeat: %d\n", m.Repeat)
	}
	if !m.CreatedAt.IsZero() {
		fmt.Fprintf(&b, "created_at: %s\n", yamlValue(m.CreatedAt.UTC().Format(time.RFC3339)))
	}
	b.WriteString("steps:\n")
	for _, s := range m.Steps {
		b.WriteString("  - op: " + yamlValue(s.Op) + "\n")
		field := func(name string, n int) {
			if n != 0 {
				fmt.Fprintf(&b, "    %s: %d\n", name, n)
			}
		}
		field("x", s.X)
		field("y", s.Y)
		field("x2", s.X2)
		field("y2", s.Y2)
		field("duration_ms", s.DurationMs)
		if s.Text != "" {
			writeYAMLString(&b, 4, "text", s.Text)
		}
		if s.Command != "" {
			writeYAMLString(&b, 4, "command", s.Command)
		}
		if s.Path != "" {
			writeYAMLString(&b, 4, "path", s.Path)
		}
		field("timeout_ms", s.TimeoutMs)
		field("interval_ms", s.IntervalMs)
	}
	return []byte(b.String()), nil
}

func writeYAMLString(b *strings.Builder, indent int, key, value string) {
	fmt.Fprintf(b, "%s%s: %s\n", strings.Repeat(" ", indent), key, yamlValue(value))
}

// yamlValue writes a string plain when that is unambiguous, quoted otherwise.
func yamlValue(s string) string {
	if plainYAML(s) {
		return s
	}
	return strconv.Quote(s)
}

func plainYAML(s string) bool {
	if s == "" || s != strings.TrimSpace(s) {
		return false
	}
	switch strings.ToLower(s) {
	case "true", "false", "null", "~", "yes", "no", "on", "off":
		return false
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return false
	}
	if strings.Contains(s, ": ") || strings.Contains(s, " #") {
		return false
	}
	switch s[0] {
	case '-', '?', ':', ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`':
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == ' ' || r == '_' || r == '-' || r == '.' || r == '/' || r == ':' || r == '@' || r == '+' || r == '=' || r == '(' || r == ')':
		default:
			return false
		}
	}
	return true
}
