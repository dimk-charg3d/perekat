package macros

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func sampleMacro() Macro {
	return Macro{
		Name:        "login flow",
		Description: "open the app and sign in",
		Device:      "tablet",
		Repeat:      2,
		CreatedAt:   time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC),
		Steps: []Step{
			{Op: OpTap, X: 100, Y: 200},
			{Op: OpSwipe, X: 1, Y: 2, X2: 3, Y2: 4, DurationMs: 250},
			{Op: OpType, Text: `say "hi": now`},
			{Op: OpWaitForText, Text: "Welcome", TimeoutMs: 5000, IntervalMs: 100},
			{Op: OpShell, Command: "getprop ro.product.model"},
			{Op: OpScreenshot, Path: "after-login.png"},
		},
	}
}

const sampleYAML = `
# a recorded macro
name: login flow
description: open the app and sign in
device: tablet
repeat: 2
created_at: 2026-12-21T10:30:00Z
steps:
  - op: tap
    x: 100
    y: 200
  - op: swipe
    x: 1
    y: 2
    x2: 3
    y2: 4
    duration_ms: 250
  - op: type
    text: 'say "hi": now'
  - op: wait_for_text
    text: Welcome
    timeout_ms: 5000
    interval_ms: 100
  - op: shell
    command: getprop ro.product.model
  - op: screenshot
    path: after-login.png
`

func TestDecodeYAML(t *testing.T) {
	got, err := DecodeYAML([]byte(sampleYAML))
	if err != nil {
		t.Fatal(err)
	}
	if want := sampleMacro(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func TestJSONYAMLRoundTrip(t *testing.T) {
	m := sampleMacro()
	jsonData, err := Marshal(m, FormatJSON)
	if err != nil {
		t.Fatal(err)
	}
	yamlData, err := Marshal(m, FormatYAML)
	if err != nil {
		t.Fatal(err)
	}
	if DetectFormat(jsonData) != FormatJSON || DetectFormat(yamlData) != FormatYAML {
		t.Fatalf("detection: json=%q yaml=%q", DetectFormat(jsonData), DetectFormat(yamlData))
	}
	for name, data := range map[string][]byte{"json": jsonData, "yaml": yamlData} {
		back, err := Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(back, m) {
			t.Fatalf("%s round trip:\ngot  %#v\nwant %#v", name, back, m)
		}
	}
}

func TestYAMLQuoting(t *testing.T) {
	m := Macro{Name: "quotes", Steps: []Step{
		{Op: OpType, Text: "true"},
		{Op: OpType, Text: "123"},
		{Op: OpType, Text: "a # b"},
		{Op: OpType, Text: "line1\nline2\ttab"},
		{Op: OpType, Text: "- leading dash"},
		{Op: OpType, Text: "plain text"},
	}}
	data, err := Marshal(m, FormatYAML)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if !reflect.DeepEqual(back, m) {
		t.Fatalf("got %#v\nwant %#v\n%s", back, m, data)
	}
}

func TestYAMLParseErrors(t *testing.T) {
	cases := []string{
		"name: x\nsteps:\n\t- op: tap\n",
		"name: \"unterminated\n",
		"steps: 5\n",
		"name: x\nsteps:\n  - op: tap\n    x: 1\n   y: 2\n",
	}
	for _, src := range cases {
		if _, err := DecodeYAML([]byte(src)); err == nil {
			t.Errorf("%q: want an error", src)
		}
	}
}

func TestParseRejectsBadDocuments(t *testing.T) {
	good := `{"name":"x","steps":[{"op":"tap","x":1,"y":2}]}`
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatal(err)
	}
	cases := []string{
		`{"name":"x"}`,
		`{"name":"x","steps":[{"op":"jump"}]}`,
		`{"name":"a/b","steps":[{"op":"tap"}]}`,
		`not a macro`,
		`{"name":"x","steps":[{"op":"tap","timeout_ms":-1}]}`,
	}
	for _, src := range cases {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%q: want an error", src)
		}
	}
}

func TestParseFormatName(t *testing.T) {
	for in, want := range map[string]Format{"": "", "auto": "", "JSON": FormatJSON, "yaml": FormatYAML, "yml": FormatYAML} {
		got, err := ParseFormatName(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseFormatName("toml"); err == nil || !strings.Contains(err.Error(), "toml") {
		t.Errorf("toml: %v", err)
	}
}
