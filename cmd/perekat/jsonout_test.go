package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func decodeEnvelope(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, data)
	}
	return doc
}

func TestJSONEnvelopeSuccess(t *testing.T) {
	var buf bytes.Buffer
	if err := jsonResult(&buf, "devices", []string{"phone"}, nil); err != nil {
		t.Fatal(err)
	}
	doc := decodeEnvelope(t, buf.Bytes())
	if doc["version"] != float64(JSONEnvelopeVersion) {
		t.Errorf("version = %v", doc["version"])
	}
	if doc["command"] != "devices" {
		t.Errorf("command = %v", doc["command"])
	}
	if _, ok := doc["error"]; ok {
		t.Errorf("error present on success: %v", doc)
	}
	if got := doc["data"].([]any); len(got) != 1 || got[0] != "phone" {
		t.Errorf("data = %v", doc["data"])
	}
}

func TestJSONEnvelopeError(t *testing.T) {
	var buf bytes.Buffer
	want := errors.New("daemon is not running")
	if got := jsonResult(&buf, "devices", nil, want); got != want {
		t.Fatalf("jsonResult returned %v, want the original error", got)
	}
	doc := decodeEnvelope(t, buf.Bytes())
	if _, ok := doc["data"]; ok {
		t.Errorf("data present with an error: %v", doc)
	}
	errObj, ok := doc["error"].(map[string]any)
	if !ok || errObj["message"] != want.Error() {
		t.Errorf("error = %v", doc["error"])
	}
}

// A partial result is kept next to the error: a failed doctor still shows
// what it found.
func TestJSONEnvelopeKeepsPartialData(t *testing.T) {
	var buf bytes.Buffer
	err := errors.New("no local model server")
	_ = jsonResult(&buf, "llm doctor", map[string]any{"ok": false, "lines": []string{"local AI: none"}}, err)
	doc := decodeEnvelope(t, buf.Bytes())
	if doc["data"] == nil || doc["error"] == nil {
		t.Fatalf("want both data and error: %v", doc)
	}
}

func TestSplitJSONFlag(t *testing.T) {
	cases := []struct {
		in     []string
		rest   []string
		asJSON bool
	}{
		{[]string{"--json", "phone"}, []string{"phone"}, true},
		{[]string{"phone", "-json"}, []string{"phone"}, true},
		{[]string{"phone"}, []string{"phone"}, false},
		{[]string{"--json", "--", "--json"}, []string{"--json"}, true},
		{nil, []string{}, false},
	}
	for _, tc := range cases {
		rest, asJSON := splitJSONFlag(tc.in)
		if asJSON != tc.asJSON || !reflect.DeepEqual(rest, tc.rest) {
			t.Errorf("splitJSONFlag(%v) = %v, %v; want %v, %v", tc.in, rest, asJSON, tc.rest, tc.asJSON)
		}
	}
}

func TestRunPlainPicksThePath(t *testing.T) {
	plainRan := false
	plain := func(a []string) error {
		plainRan = true
		if len(a) != 1 || a[0] != "phone" {
			t.Errorf("plain got %v", a)
		}
		return nil
	}
	collect := func(a []string) (any, error) {
		return map[string]any{"args": a}, nil
	}
	if err := runPlain([]string{"phone"}, "x", plain, collect); err != nil {
		t.Fatal(err)
	}
	if !plainRan {
		t.Fatal("the plain path did not run")
	}
}
