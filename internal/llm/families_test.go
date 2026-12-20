package llm

import (
	"strings"
	"testing"
)

// TestParseTextToolCallsFamilies checks one answer per family: each spelling
// is recognized by the shared parser and leaves the surrounding text.
func TestParseTextToolCallsFamilies(t *testing.T) {
	cases := []struct {
		name      string
		model     string
		text      string
		wantName  string
		wantArgs  string
		wantRest  string
		wantCalls int
	}{
		{
			name:     "qwen tag",
			model:    "qwen2.5-coder",
			text:     `looking <tool_call>{"name":"perekat_screen_capture","arguments":{"device":"tablet"}}</tool_call>`,
			wantName: "perekat_screen_capture", wantArgs: `{"device":"tablet"}`, wantRest: "looking", wantCalls: 1,
		},
		{
			name:     "llama python tag with a JSON call",
			model:    "llama-3.1-8b",
			text:     `<|python_tag|>{"name":"brave_search","parameters":{"query":"cats"}}`,
			wantName: "brave_search", wantArgs: `{"query":"cats"}`, wantRest: "", wantCalls: 1,
		},
		{
			name:     "llama python tag with a python call",
			model:    "llama-3.2-3b",
			text:     `<|python_tag|>brave_search.call(query="cats", count=3)`,
			wantName: "brave_search", wantArgs: `{"count":3,"query":"cats"}`, wantRest: "", wantCalls: 1,
		},
		{
			name:     "gemma tool_code with print",
			model:    "gemma-3-4b",
			text:     "```tool_code\nprint(default_api.get_weather(city=\"Tokyo\", days=2))\n```",
			wantName: "get_weather", wantArgs: `{"city":"Tokyo","days":2}`, wantRest: "", wantCalls: 1,
		},
		{
			name:     "gemma tool_code with JSON",
			model:    "gemma-2-9b",
			text:     "```tool_code\n{\"name\":\"ping\",\"arguments\":{\"n\":1}}\n```",
			wantName: "ping", wantArgs: `{"n":1}`, wantRest: "", wantCalls: 1,
		},
		{
			name:     "mistral tool calls list",
			model:    "mistral-nemo",
			text:     `[TOOL_CALLS] [{"name":"open_file","arguments":{"path":"/tmp/a"}}]`,
			wantName: "open_file", wantArgs: `{"path":"/tmp/a"}`, wantRest: "", wantCalls: 1,
		},
		{
			name:     "deepseek special tokens",
			model:    "deepseek-r1",
			text:     `<｜tool▁calls▁begin｜><｜tool▁call▁begin｜>get_weather<｜tool▁sep｜>{"city":"Tokyo"}<｜tool▁call▁end｜><｜tool▁calls▁end｜>`,
			wantName: "get_weather", wantArgs: `{"city":"Tokyo"}`, wantRest: "", wantCalls: 1,
		},
		{
			name:     "deepseek underscore spelling",
			model:    "DeepSeek-V3",
			text:     `<|tool_call_begin|>functions.ping<|tool_sep|>{"n":2}<|tool_call_end|>`,
			wantName: "functions.ping", wantArgs: `{"n":2}`, wantRest: "", wantCalls: 1,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls, rest := ParseTextToolCallsFor(c.model, c.text)
			if len(calls) != c.wantCalls {
				t.Fatalf("calls = %+v", calls)
			}
			if calls[0].Name != c.wantName {
				t.Errorf("name = %q, want %q", calls[0].Name, c.wantName)
			}
			if calls[0].Arguments != c.wantArgs {
				t.Errorf("arguments = %q, want %q", calls[0].Arguments, c.wantArgs)
			}
			if rest != c.wantRest {
				t.Errorf("rest = %q, want %q", rest, c.wantRest)
			}
			if calls[0].ID == "" {
				t.Error("the call has no id")
			}
		})
	}
}

func TestFamilyOf(t *testing.T) {
	cases := map[string]Family{
		"qwen2.5:7b":         FamilyQwen,
		"llama-3.1-8b":       FamilyLlama,
		"gemma-3-4b":         FamilyGemma,
		"mistral-nemo":       FamilyMistral,
		"mixtral-8x7b":       FamilyMistral,
		"deepseek-r1:latest": FamilyDeepSeek,
		"some-model":         FamilyGeneric,
	}
	for model, want := range cases {
		if got := FamilyOf(model); got != want {
			t.Errorf("FamilyOf(%q) = %q, want %q", model, got, want)
		}
	}
}

// TestParseTextToolCallsForNarrowsVariants proves the family hint matters: a
// Gemma fence is not read as a Qwen answer.
func TestParseTextToolCallsForNarrowsVariants(t *testing.T) {
	text := "```tool_code\nprint(get_weather(city=\"Tokyo\"))\n```"
	if calls, _ := ParseTextToolCallsFor("qwen2.5", text); calls != nil {
		t.Errorf("qwen parsed a gemma block: %+v", calls)
	}
	calls, _ := ParseTextToolCallsFor("gemma-3-4b", text)
	if len(calls) != 1 || calls[0].Name != "get_weather" {
		t.Errorf("gemma calls = %+v", calls)
	}
	// An unknown model tries every variant.
	calls, _ = ParseTextToolCallsFor("mystery", text)
	if len(calls) != 1 {
		t.Errorf("generic calls = %+v", calls)
	}
}

func TestParseTextToolCallsLlamaKeepsProse(t *testing.T) {
	text := "I will search. <|python_tag|>{\"name\":\"search\",\"arguments\":{}} and then read."
	calls, rest := ParseTextToolCallsFor("llama-3.1", text)
	if len(calls) != 1 || calls[0].Name != "search" {
		t.Fatalf("calls = %+v", calls)
	}
	if !strings.Contains(rest, "I will search.") || !strings.Contains(rest, "and then read.") {
		t.Errorf("rest = %q", rest)
	}
}
