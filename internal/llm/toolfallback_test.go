package llm

import (
	"strings"
	"testing"
)

func TestParseTextToolCalls(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		calls     []ToolCall
		rest      string
		arguments []string
	}{
		{
			name:      "tag with name and object arguments",
			text:      `let me look <tool_call>{"name":"perekat_screen_capture","arguments":{"device":"tablet"}}</tool_call>`,
			calls:     []ToolCall{{Name: "perekat_screen_capture"}},
			rest:      "let me look",
			arguments: []string{`{"device":"tablet"}`},
		},
		{
			name:      "function nesting",
			text:      `<tool_call>{"function":{"name":"perekat_device_ui_tree","arguments":{"device":"tablet"}}}</tool_call>`,
			calls:     []ToolCall{{Name: "perekat_device_ui_tree"}},
			arguments: []string{`{"device":"tablet"}`},
		},
		{
			name:      "arguments as a JSON string",
			text:      `<tool_call>{"tool":"t","args":"{\"x\":1}"}</tool_call>`,
			calls:     []ToolCall{{Name: "t"}},
			arguments: []string{`{"x":1}`},
		},
		{
			name: "a list of calls",
			text: `<tool_call>[{"name":"a","arguments":{}},{"name":"b","parameters":{"y":2}}]</tool_call>`,
			calls: []ToolCall{
				{Name: "a"}, {Name: "b"},
			},
			arguments: []string{"{}", `{"y":2}`},
		},
		{
			name:      "tool_calls wrapper",
			text:      "<tool_call>{\"tool_calls\":[{\"name\":\"a\",\"arguments\":{}}]}</tool_call>",
			calls:     []ToolCall{{Name: "a"}},
			arguments: []string{"{}"},
		},
		{
			name:      "fenced block",
			text:      "```tool_call\n{\"name\":\"a\",\"arguments\":{\"z\":3}}\n```",
			calls:     []ToolCall{{Name: "a"}},
			arguments: []string{`{"z":3}`},
		},
		{
			name:      "missing arguments become an empty object",
			text:      `<tool_call>{"name":"ping"}</tool_call>`,
			calls:     []ToolCall{{Name: "ping"}},
			arguments: []string{"{}"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls, rest := ParseTextToolCalls(c.text)
			if len(calls) != len(c.calls) {
				t.Fatalf("calls = %+v", calls)
			}
			for i, want := range c.calls {
				if calls[i].Name != want.Name {
					t.Errorf("call %d name = %q, want %q", i, calls[i].Name, want.Name)
				}
				if calls[i].ID == "" {
					t.Errorf("call %d has no id", i)
				}
				if c.arguments != nil && calls[i].Arguments != c.arguments[i] {
					t.Errorf("call %d arguments = %q, want %q", i, calls[i].Arguments, c.arguments[i])
				}
			}
			if rest != c.rest {
				t.Errorf("rest = %q, want %q", rest, c.rest)
			}
		})
	}
}

func TestParseTextToolCallsIgnoresPlainText(t *testing.T) {
	for _, text := range []string{
		"the screen shows a settings page",
		`{"name":"not a call"}`,
		"```json\n{\"name\":\"a\"}\n```",
		`<tool_call>not json</tool_call>`,
	} {
		calls, rest := ParseTextToolCalls(text)
		if calls != nil {
			t.Errorf("ParseTextToolCalls(%q) calls = %+v", text, calls)
		}
		if rest != text {
			t.Errorf("ParseTextToolCalls(%q) rest = %q", text, rest)
		}
	}
}

func TestParseTextToolCallsKeepsMalformedBlocks(t *testing.T) {
	text := `before <tool_call>{"name": broken}</tool_call> after`
	calls, rest := ParseTextToolCalls(text)
	if calls != nil {
		t.Fatalf("calls = %+v", calls)
	}
	if rest != text {
		t.Errorf("rest = %q", rest)
	}
}

func TestParseTextToolCallsNumbersIDs(t *testing.T) {
	calls, _ := ParseTextToolCalls(`<tool_call>{"name":"a"}</tool_call><tool_call>{"name":"b"}</tool_call>`)
	if len(calls) != 2 || calls[0].ID == calls[1].ID {
		t.Fatalf("calls = %+v", calls)
	}
	if !strings.HasPrefix(calls[0].ID, "text-") {
		t.Errorf("id = %q", calls[0].ID)
	}
}
