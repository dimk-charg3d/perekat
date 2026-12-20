package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Family is a model family whose text tool-call syntax differs. A local model
// that cannot call tools natively still prints something recognizable; the
// parser below knows the common spellings of each family.
type Family string

const (
	// FamilyGeneric means the family is unknown: every variant is tried.
	FamilyGeneric Family = ""
	// FamilyQwen prints <tool_call>{"name": ..., "arguments": ...}</tool_call>.
	FamilyQwen Family = "qwen"
	// FamilyLlama prints <|python_tag|> followed by a JSON call or a Python
	// call such as brave_search.call(query="...").
	FamilyLlama Family = "llama"
	// FamilyGemma wraps calls in a ```tool_code fence, often as
	// print(name(key="value")).
	FamilyGemma Family = "gemma"
	// FamilyMistral prints [TOOL_CALLS] followed by a JSON list.
	FamilyMistral Family = "mistral"
	// FamilyDeepSeek uses special tokens around the name and the arguments.
	FamilyDeepSeek Family = "deepseek"
)

// FamilyOf guesses the family from a model name. It is a hint: the general
// parser understands every family's syntax, this only narrows the variants
// tried for an ambiguous answer.
func FamilyOf(model string) Family {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "qwen"):
		return FamilyQwen
	case strings.Contains(m, "deepseek"):
		return FamilyDeepSeek
	case strings.Contains(m, "gemma"):
		return FamilyGemma
	case strings.Contains(m, "mistral"), strings.Contains(m, "mixtral"), strings.Contains(m, "devstral"), strings.Contains(m, "codestral"):
		return FamilyMistral
	case strings.Contains(m, "llama"), strings.Contains(m, "hermes"), strings.Contains(m, "granite"):
		return FamilyLlama
	}
	return FamilyGeneric
}

// textVariant rewrites one family's syntax into the common
// <tool_call>...</tool_call> form.
type textVariant struct {
	family Family
	apply  func(string) string
}

// textVariants are the rewrites of the fallback parser. The tag form is shared
// by Qwen and most others, so it is always applied.
var textVariants = []textVariant{
	{FamilyQwen, tagifyToolFences},
	{FamilyLlama, tagifyLlamaPythonTag},
	{FamilyGemma, tagifyGemmaToolCode},
	{FamilyMistral, tagifyMistralToolCalls},
	{FamilyDeepSeek, tagifyDeepSeekToolCalls},
}

// normalizeToolText turns every family's spelling into tag blocks. only
// restricts the family-specific rewrites; the shared tag form always runs.
func normalizeToolText(text string, only Family) string {
	for _, v := range textVariants {
		if only != FamilyGeneric && v.family != FamilyQwen && v.family != only {
			continue
		}
		text = v.apply(text)
	}
	return text
}

// jsonValueLen returns the length of the JSON value at the start of s,
// including any leading whitespace, or 0 when s does not start with one.
func jsonValueLen(s string) int {
	trimmed := strings.TrimLeft(s, " \t\r\n")
	lead := len(s) - len(trimmed)
	dec := json.NewDecoder(strings.NewReader(trimmed))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return 0
	}
	return lead + int(dec.InputOffset())
}

// tagifyLlamaPythonTag turns <|python_tag|>{...} into a tag block. Llama also
// prints a bare Python call after the tag; that is read too.
func tagifyLlamaPythonTag(text string) string {
	const tag = "<|python_tag|>"
	for {
		start := strings.Index(text, tag)
		if start < 0 {
			return text
		}
		after := start + len(tag)
		rest := text[after:]
		if n := jsonValueLen(rest); n > 0 {
			text = text[:start] + toolCallOpen + strings.TrimSpace(rest[:n]) + toolCallClose + rest[n:]
			continue
		}
		if call, n, ok := parsePythonCall(rest); ok {
			text = text[:start] + tagBlock(call) + rest[n:]
			continue
		}
		// Not a call: drop the marker, keep the words.
		text = text[:start] + rest
	}
}

// tagifyMistralToolCalls turns [TOOL_CALLS][...] into a tag block.
func tagifyMistralToolCalls(text string) string {
	const tag = "[TOOL_CALLS]"
	for {
		start := strings.Index(text, tag)
		if start < 0 {
			return text
		}
		after := start + len(tag)
		rest := text[after:]
		n := jsonValueLen(rest)
		if n == 0 {
			text = text[:start] + rest
			continue
		}
		text = text[:start] + toolCallOpen + strings.TrimSpace(rest[:n]) + toolCallClose + rest[n:]
	}
}

// DeepSeek prints tool calls between special tokens, with two spellings: the
// visible one uses U+2581 (▁) where the tokenizer uses an underscore.
var (
	deepSeekCallOpen  = []string{"<|tool▁call▁begin|>", "<｜tool▁call▁begin｜>", "<|tool_call_begin|>", "<｜tool_call_begin｜>"}
	deepSeekCallClose = []string{"<|tool▁call▁end|>", "<｜tool▁call▁end｜>", "<|tool_call_end|>", "<｜tool_call_end｜>"}
	deepSeekSep       = []string{"<｜tool▁sep｜>", "<|tool▁sep|>", "<|tool_sep|>", "<｜tool_sep｜>"}
	deepSeekWrappers  = []string{"<｜tool▁calls▁begin｜>", "<|tool▁calls▁begin|>", "<|tool_calls_begin|>", "<｜tool▁calls▁end｜>", "<|tool▁calls▁end|>", "<|tool_calls_end|>"}
)

// tagifyDeepSeekToolCalls turns DeepSeek's token blocks into tag blocks.
func tagifyDeepSeekToolCalls(text string) string {
	for _, tok := range deepSeekWrappers {
		text = strings.ReplaceAll(text, tok, "")
	}
	var out strings.Builder
	remain := text
	for {
		start, open := indexAnyToken(remain, deepSeekCallOpen)
		if start < 0 {
			break
		}
		body := start + len(open)
		offset, close := indexAnyToken(remain[body:], deepSeekCallClose)
		if offset < 0 {
			break
		}
		end := body + offset
		name, args := splitDeepSeekPayload(remain[body:end])
		if name == "" {
			// Unreadable block: keep it verbatim.
			out.WriteString(remain[:end+len(close)])
			remain = remain[end+len(close):]
			continue
		}
		out.WriteString(remain[:start])
		out.WriteString(tagBlock(ToolCall{Name: name, Arguments: normalizeArguments(json.RawMessage(args))}))
		remain = remain[end+len(close):]
	}
	out.WriteString(remain)
	return out.String()
}

// splitDeepSeekPayload separates the function name from its arguments.
func splitDeepSeekPayload(payload string) (name, args string) {
	for _, sep := range deepSeekSep {
		if i := strings.Index(payload, sep); i >= 0 {
			return strings.TrimSpace(payload[:i]), strings.TrimSpace(payload[i+len(sep):])
		}
	}
	// Some exports put the name and a JSON object on separate lines.
	if i := strings.IndexByte(payload, '\n'); i >= 0 {
		return strings.TrimSpace(payload[:i]), strings.TrimSpace(payload[i+1:])
	}
	if i := strings.IndexByte(payload, '{'); i > 0 {
		return strings.TrimSpace(payload[:i]), strings.TrimSpace(payload[i:])
	}
	return "", ""
}

// indexAnyToken finds the earliest of several markers.
func indexAnyToken(s string, tokens []string) (int, string) {
	best, bestTok := -1, ""
	for _, tok := range tokens {
		if i := strings.Index(s, tok); i >= 0 && (best < 0 || i < best) {
			best, bestTok = i, tok
		}
	}
	return best, bestTok
}

// tagifyGemmaToolCode turns a ```tool_code fence into a tag block. Gemma
// prints either JSON or a Python call, usually wrapped in print(...).
func tagifyGemmaToolCode(text string) string {
	const marker = "```tool_code"
	for {
		start := strings.Index(text, marker)
		if start < 0 {
			return text
		}
		after := start + len(marker)
		lineEnd := strings.IndexByte(text[after:], '\n')
		if lineEnd < 0 {
			return text
		}
		bodyStart := after + lineEnd + 1
		offset := strings.Index(text[bodyStart:], "```")
		if offset < 0 {
			return text
		}
		end := bodyStart + offset
		body := stripPrint(text[bodyStart:end])
		payload, ok := gemmaPayload(body)
		if !ok {
			// Not a call: keep the code, drop the fence.
			text = text[:start] + body + text[end+3:]
			continue
		}
		text = text[:start] + toolCallOpen + payload + toolCallClose + text[end+3:]
	}
}

// gemmaPayload reads the body of a tool_code fence as JSON or a Python call.
func gemmaPayload(body string) (string, bool) {
	body = strings.TrimSpace(body)
	if n := jsonValueLen(body); n > 0 && strings.TrimSpace(body[n:]) == "" {
		return body[:n], true
	}
	call, _, ok := parsePythonCall(body)
	if !ok {
		return "", false
	}
	block := tagBlock(call)
	return strings.TrimSuffix(strings.TrimPrefix(block, toolCallOpen), toolCallClose), true
}

// stripPrint removes a print(...) wrapper from a code expression.
func stripPrint(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "print(") && strings.HasSuffix(s, ")") {
		return strings.TrimSpace(s[len("print(") : len(s)-1])
	}
	return s
}

// tagBlock renders one call in the common tag form.
func tagBlock(call ToolCall) string {
	payload, err := json.Marshal(struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}{Name: call.Name, Arguments: json.RawMessage(normalizeArguments(json.RawMessage(call.Arguments)))})
	if err != nil {
		return ""
	}
	return toolCallOpen + string(payload) + toolCallClose
}

// parsePythonCall reads a call such as name(key="value", n=2) and returns it
// with the number of bytes consumed from the start of s.
func parsePythonCall(s string) (ToolCall, int, bool) {
	lead := len(s) - len(strings.TrimLeft(s, " \t\r\n"))
	rest := s[lead:]
	i := 0
	for i < len(rest) && isCallNameByte(rest[i]) {
		i++
	}
	if i == 0 {
		return ToolCall{}, 0, false
	}
	name := rest[:i]
	name = pythonToolName(name)
	tail := rest[i:]
	spaces := len(tail) - len(strings.TrimLeft(tail, " \t"))
	rest = tail[spaces:]
	if !strings.HasPrefix(rest, "(") {
		return ToolCall{}, 0, false
	}
	end := matchingParen(rest)
	if end < 0 {
		return ToolCall{}, 0, false
	}
	args := map[string]any{}
	positional := 0
	for _, piece := range splitTopLevel(rest[1:end], ',') {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			continue
		}
		if key, value, ok := cutTopLevel(piece, '='); ok {
			args[strings.TrimSpace(key)] = pythonValue(value)
			continue
		}
		args[fmt.Sprintf("arg%d", positional)] = pythonValue(piece)
		positional++
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return ToolCall{}, 0, false
	}
	consumed := lead + i + spaces + end + 1
	return ToolCall{Name: name, Arguments: string(raw)}, consumed, true
}

// matchingParen returns the index of the ')' that closes the '(' at s[0].
func matchingParen(s string) int {
	depth := 0
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case quote:
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		case ']', '}':
			depth--
		}
	}
	return -1
}

// isCallNameByte reports whether b may appear in a function name.
func isCallNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.' || b == '-'
}

// pythonToolName turns a dotted Python path into a tool name. Models write
// namespaces two ways: default_api.get_weather (the tool is the last part)
// and brave_search.call (the tool is the part before the method).
func pythonToolName(name string) string {
	parts := strings.Split(name, ".")
	if len(parts) < 2 {
		return name
	}
	switch last := parts[len(parts)-1]; last {
	case "call", "call_tool", "invoke", "run":
		return parts[len(parts)-2]
	default:
		return last
	}
}

// splitTopLevel splits s on sep outside strings and brackets.
func splitTopLevel(s string, sep byte) []string {
	var out []string
	start, depth := 0, 0
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case quote:
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// cutTopLevel splits s at the first sep outside strings and brackets.
func cutTopLevel(s string, sep byte) (before, after string, ok bool) {
	depth := 0
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case quote:
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case sep:
			if depth == 0 {
				return s[:i], s[i+1:], true
			}
		}
	}
	return s, "", false
}

// pythonValue reads a Python literal as a JSON value.
func pythonValue(s string) any {
	s = strings.TrimSpace(s)
	switch s {
	case "True":
		return true
	case "False":
		return false
	case "None":
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err == nil {
		return v
	}
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}
