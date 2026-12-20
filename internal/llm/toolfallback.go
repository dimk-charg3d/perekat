package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// toolCallInstructions is appended to the system prompt when tools are
// offered: a small local model that cannot call tools natively can still ask
// for one with a block of text.
const toolCallInstructions = `To use a tool, call it through the tool API. If this server does not accept tool calls, print exactly one block per call and nothing else around it:
<tool_call>{"name": "<tool name>", "arguments": {<JSON object>}}</tool_call>`

// toolCallTags bound a fallback call in an answer.
const (
	toolCallOpen  = "<tool_call>"
	toolCallClose = "</tool_call>"
)

// ParseTextToolCalls extracts fallback tool calls from an answer and returns
// the text that is left around them. It understands the text forms of the
// Qwen, Llama, Gemma, Mistral and DeepSeek families: a JSON object with "name"
// and "arguments" (or the "function" nesting and "tool"/"args" synonyms other
// models print), a list of such objects, or a {"tool_calls": [...]} wrapper,
// inside <tool_call> tags, a ```tool_call fence, Llama's <|python_tag|>,
// Gemma's ```tool_code, Mistral's [TOOL_CALLS] or DeepSeek's special tokens.
// A block that is not valid JSON is left in the text untouched.
func ParseTextToolCalls(text string) (calls []ToolCall, rest string) {
	return parseToolText(text, FamilyGeneric)
}

// ParseTextToolCallsFor parses an answer of a named model. The family is
// guessed from the model name, which narrows the variants tried for an
// ambiguous answer; an unknown model gets all of them.
func ParseTextToolCallsFor(model, text string) (calls []ToolCall, rest string) {
	return parseToolText(text, FamilyOf(model))
}

// parseToolText normalizes a family's syntax and then reads tag blocks.
func parseToolText(text string, family Family) (calls []ToolCall, rest string) {
	remain := normalizeToolText(text, family)
	var kept strings.Builder
	for {
		start := strings.Index(remain, toolCallOpen)
		if start < 0 {
			break
		}
		end := strings.Index(remain[start:], toolCallClose)
		if end < 0 {
			break
		}
		end += start
		payload := remain[start+len(toolCallOpen) : end]
		parsed, ok := parseToolCallPayload(payload)
		if !ok {
			// Keep an unreadable block verbatim; it may be prose the model
			// wrote, not a call.
			kept.WriteString(remain[:end+len(toolCallClose)])
			remain = remain[end+len(toolCallClose):]
			continue
		}
		kept.WriteString(remain[:start])
		calls = append(calls, parsed...)
		remain = remain[end+len(toolCallClose):]
	}
	if len(calls) == 0 {
		return nil, text
	}
	kept.WriteString(remain)
	for i := range calls {
		if calls[i].ID == "" {
			calls[i].ID = fmt.Sprintf("text-%d", i+1)
		}
	}
	return calls, strings.TrimSpace(kept.String())
}

// tagifyToolFences turns a ```tool_call fence into the tag form, so both
// spellings share one parser. Only a fence that names a tool call is touched:
// an ordinary code block stays text.
func tagifyToolFences(text string) string {
	for _, marker := range []string{"```tool_calls", "```tool_call"} {
		for {
			start := strings.Index(text, marker)
			if start < 0 {
				break
			}
			after := start + len(marker)
			// ```tool_call must not swallow ```tool_calls.
			if after < len(text) && text[after] != '\n' && text[after] != '\r' && text[after] != ' ' {
				break
			}
			end := strings.Index(text[after:], "```")
			if end < 0 {
				break
			}
			end += after
			text = text[:start] + toolCallOpen + text[after:end] + toolCallClose + text[end+3:]
		}
	}
	return text
}

// parseToolCallPayload reads the body of one block.
func parseToolCallPayload(raw string) ([]ToolCall, bool) {
	raw = stripCodeFence(raw)
	if raw == "" {
		return nil, false
	}
	if strings.HasPrefix(raw, "[") {
		var list []json.RawMessage
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			return nil, false
		}
		var out []ToolCall
		for _, item := range list {
			calls, ok := parseOneToolCall(item)
			if !ok {
				return nil, false
			}
			out = append(out, calls...)
		}
		return out, len(out) > 0
	}
	return parseOneToolCall([]byte(raw))
}

// textFunction is the nested function object some models print.
type textFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// parseOneToolCall reads one JSON object as a tool call.
func parseOneToolCall(raw []byte) ([]ToolCall, bool) {
	var wrapper struct {
		ToolCalls []json.RawMessage `json:"tool_calls"`
	}
	if err := json.Unmarshal(raw, &wrapper); err == nil && len(wrapper.ToolCalls) > 0 {
		var out []ToolCall
		for _, item := range wrapper.ToolCalls {
			calls, ok := parseOneToolCall(item)
			if !ok {
				return nil, false
			}
			out = append(out, calls...)
		}
		return out, true
	}
	var c struct {
		Name       string          `json:"name"`
		Tool       string          `json:"tool"`
		Arguments  json.RawMessage `json:"arguments"`
		Args       json.RawMessage `json:"args"`
		Parameters json.RawMessage `json:"parameters"`
		Input      json.RawMessage `json:"input"`
		Function   *textFunction   `json:"function"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, false
	}
	name := c.Name
	if name == "" {
		name = c.Tool
	}
	args := firstJSON(c.Arguments, c.Args, c.Parameters, c.Input)
	if c.Function != nil {
		if name == "" {
			name = c.Function.Name
		}
		args = firstJSON(args, c.Function.Arguments)
	}
	if name == "" {
		return nil, false
	}
	return []ToolCall{{Name: name, Arguments: normalizeArguments(args)}}, true
}

// firstJSON returns the first non-empty raw value.
func firstJSON(values ...json.RawMessage) json.RawMessage {
	for _, v := range values {
		if len(strings.TrimSpace(string(v))) > 0 && string(v) != "null" {
			return v
		}
	}
	return nil
}

// normalizeArguments makes a JSON object of whatever the model printed:
// an object is kept, a string holding an object is unwrapped, and any other
// value is put under "value" so the arguments stay valid JSON.
func normalizeArguments(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	switch trimmed[0] {
	case '{', '[':
		return trimmed
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			s = strings.TrimSpace(s)
			if s != "" && (s[0] == '{' || s[0] == '[') && json.Valid([]byte(s)) {
				return s
			}
			wrapped, _ := json.Marshal(map[string]string{"value": s})
			return string(wrapped)
		}
	}
	return `{"value":` + trimmed + `}`
}

// stripCodeFence removes a markdown fence around a block body.
func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	} else {
		return ""
	}
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
