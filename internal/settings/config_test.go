package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustConfig(t *testing.T, data string) Config {
	t.Helper()
	cfg, err := ParseConfig([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "modules.json")
	original := mustConfig(t, `{
		"version": 2,
		"modules": {
			"battery": {"intervalSeconds": 30},
			"devices": {"aliases": {"home": "R58M"}, "tags": {"lab": ["a", "b"]}}
		}
	}`)
	if err := original.Save(first); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadConfig(first)
	if err != nil {
		t.Fatal(err)
	}
	if changes := loaded.Diff(original); len(changes) != 0 {
		t.Fatalf("load changed the document: %+v", changes)
	}

	exported, err := loaded.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(dir, "imported.json")
	parsed, err := ParseConfig(exported)
	if err != nil {
		t.Fatal(err)
	}
	if err := parsed.Save(second); err != nil {
		t.Fatal(err)
	}
	again, err := LoadConfig(second)
	if err != nil {
		t.Fatal(err)
	}
	if changes := again.Diff(original); len(changes) != 0 {
		t.Fatalf("round trip changed the document: %+v", changes)
	}
	info, err := os.Stat(second)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestConfigMaskSecrets(t *testing.T) {
	cfg := mustConfig(t, `{
		"version": 2,
		"modules": {
			"agent": {
				"token": "s3cret-token",
				"nested": {"apiKey": "key-123", "label": "visible"},
				"authorization": "Bearer abc",
				"tokenCount": 3,
				"intervalSeconds": 30,
				"allowedTools": ["perekat_fs_read"]
			}
		}
	}`)
	masked := cfg.Masked()

	agent := masked["modules"].(map[string]any)["agent"].(map[string]any)
	if agent["token"] != Masked || agent["authorization"] != Masked {
		t.Fatalf("secret keys not masked: %#v", agent)
	}
	if canonical(agent["tokenCount"]) != "3" {
		t.Fatalf("tokenCount should not be masked: %#v", agent["tokenCount"])
	}
	if canonical(agent["intervalSeconds"]) != "30" {
		t.Fatalf("intervalSeconds changed: %#v", agent["intervalSeconds"])
	}
	nested := agent["nested"].(map[string]any)
	if nested["apiKey"] != Masked || nested["label"] != "visible" {
		t.Fatalf("nested mask = %#v", nested)
	}

	data, err := masked.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"s3cret-token", "key-123", "Bearer abc"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("masked export still contains %q:\n%s", secret, data)
		}
	}

	// Masking is a copy, not a change of the store.
	raw, _ := cfg.Marshal()
	if !strings.Contains(string(raw), "s3cret-token") {
		t.Fatal("Masked modified the original document")
	}
}

func TestConfigImportKeepsMaskedSecrets(t *testing.T) {
	current := mustConfig(t, `{"version":2,"modules":{"agent":{"token":"real","other":1}}}`)
	exported := current.Masked()
	exported["modules"].(map[string]any)["agent"].(map[string]any)["other"] = 2

	merged, report := current.Import(exported, ImportOptions{})
	agent := merged["modules"].(map[string]any)["agent"].(map[string]any)
	if agent["token"] != "real" {
		t.Fatalf("a masked value overwrote a real secret: %#v", agent)
	}
	if canonical(agent["other"]) != "2" {
		t.Fatalf("a visible value was not imported: %#v", agent)
	}
	if len(report.Kept) != 1 || report.Kept[0] != "modules.agent.token" {
		t.Fatalf("kept = %v", report.Kept)
	}

	dropped, _ := current.Import(exported, ImportOptions{DropMasked: true})
	if got := dropped["modules"].(map[string]any)["agent"].(map[string]any)["token"]; got != Masked {
		t.Fatalf("DropMasked token = %#v", got)
	}

	replaced, _ := current.Import(exported, ImportOptions{Replace: true})
	replacedAgent := replaced["modules"].(map[string]any)["agent"].(map[string]any)
	if replacedAgent["token"] != "real" {
		t.Fatalf("replace lost the secret: %#v", replacedAgent)
	}
	if _, ok := replacedAgent["other"]; !ok {
		t.Fatal("replace lost an imported key")
	}
}

func TestConfigImportDropsMaskedWithNothingToKeep(t *testing.T) {
	current := mustConfig(t, `{"version":2,"modules":{"agent":{"other":1}}}`)
	src := mustConfig(t, `{"version":2,"modules":{"agent":{"token":"[redacted]"}}}`)
	result, report := current.Import(src, ImportOptions{Replace: true})
	agent := result["modules"].(map[string]any)["agent"].(map[string]any)
	if _, ok := agent["token"]; ok {
		t.Fatalf("a placeholder was written: %#v", agent)
	}
	if len(report.Dropped) != 1 || report.Dropped[0] != "modules.agent.token" {
		t.Fatalf("dropped = %v", report.Dropped)
	}
}

func TestConfigDiff(t *testing.T) {
	old := mustConfig(t, `{"version":2,"modules":{"a":{"same":1,"gone":true,"secret":{"token":"old"}}}}`)
	new := mustConfig(t, `{"version":2,"modules":{"a":{"same":1,"secret":{"token":"new"},"added":"x"}}}`)
	changes := old.Diff(new)
	want := []string{"modules.a.added:added", "modules.a.gone:removed", "modules.a.secret.token:changed"}
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v", changes)
	}
	for i, ch := range changes {
		if got := ch.Path + ":" + ch.Kind; got != want[i] {
			t.Fatalf("change %d = %s, want %s", i, got, want[i])
		}
	}

	masked := old.MaskedDiff(new)
	for _, ch := range masked {
		if ch.Path == "modules.a.secret.token" && (ch.Old != Masked || ch.New != Masked) {
			t.Fatalf("diff leaked a secret: %+v", ch)
		}
	}
	if changes := old.Diff(old); len(changes) != 0 {
		t.Fatalf("a document differs from itself: %+v", changes)
	}
}

func TestConfigValidate(t *testing.T) {
	good := mustConfig(t, `{"version":2,"modules":{"battery":{"intervalSeconds":30}}}`)
	if err := good.Validate(Schema{Settings: true}); err != nil {
		t.Fatal(err)
	}

	garbage := []struct {
		name string
		data string
		want string
	}{
		{"root is an array", `[1,2]`, "must be a JSON object"},
		{"two values", `{} {}`, "more than one value"},
		{"bad version", `{"version":"two","modules":{}}`, "version"},
		{"newer version", `{"version":99,"modules":{}}`, "newer"},
		{"modules is an array", `{"version":2,"modules":[]}`, "modules"},
		{"bad namespace", `{"version":2,"modules":{"Bad_NS":{}}}`, "namespace"},
		{"module is not an object", `{"version":2,"modules":{"a":1}}`, "must be an object"},
		{"empty key", `{"version":2,"modules":{"a":{"":1}}}`, "empty key"},
		{"missing version", `{"modules":{}}`, "version: missing"},
		{"stray top-level key", `{"version":2,"modules":{},"extra":1}`, "unknown top-level key"},
	}
	for _, tc := range garbage {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			var cfg Config
			if tc.name == "root is an array" || tc.name == "two values" {
				_, err = ParseConfig([]byte(tc.data))
			} else {
				cfg = mustConfig(t, tc.data)
				err = cfg.Validate(Schema{Settings: true})
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}

	schema := Schema{
		Settings:   true,
		Strict:     true,
		Namespaces: map[string]map[string]ValueType{"battery": {"intervalSeconds": TypeNumber}},
	}
	if err := good.Validate(schema); err != nil {
		t.Fatal(err)
	}
	badType := mustConfig(t, `{"version":2,"modules":{"battery":{"intervalSeconds":"soon"}}}`)
	if err := badType.Validate(schema); err == nil || !strings.Contains(err.Error(), "want number") {
		t.Fatalf("type error = %v", err)
	}
	unknown := mustConfig(t, `{"version":2,"modules":{"other":{"x":1}}}`)
	if err := unknown.Validate(schema); err == nil || !strings.Contains(err.Error(), "unknown namespace") {
		t.Fatalf("unknown namespace = %v", err)
	}
	if err := unknown.Validate(Schema{Settings: true}); err != nil {
		t.Fatalf("non-strict rejected an unknown namespace: %v", err)
	}
}

func TestStoreSchema(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "modules.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register("battery", map[string]any{"enabled": true, "interval": 60}); err != nil {
		t.Fatal(err)
	}
	schema := s.Schema()
	if !schema.Settings || schema.Namespaces["battery"]["enabled"] != TypeBool || schema.Namespaces["battery"]["interval"] != TypeNumber {
		t.Fatalf("schema = %+v", schema)
	}
}
