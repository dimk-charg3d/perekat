package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSnippetForJSONClients(t *testing.T) {
	clients := []string{"claude-desktop", "claude-code", "cursor", "opencode", "zed", "vscode", "windsurf", "jetbrains"}
	for _, client := range clients {
		snippet, err := SnippetFor(client, "/usr/bin/perekat")
		if err != nil {
			t.Fatalf("%s: %v", client, err)
		}
		var v any
		if err := json.Unmarshal([]byte(snippet), &v); err != nil {
			t.Fatalf("%s is not valid JSON: %v\n%s", client, err, snippet)
		}
		if !strings.Contains(snippet, "/usr/bin/perekat") || !strings.Contains(snippet, "mcp") {
			t.Fatalf("%s snippet lacks the command: %s", client, snippet)
		}
	}
}

func TestSnippetForCodex(t *testing.T) {
	snippet, err := SnippetFor("codex", "/usr/bin/perekat")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snippet, "[mcp_servers.perekat]") || !strings.Contains(snippet, `"/usr/bin/perekat"`) {
		t.Fatalf("codex snippet = %s", snippet)
	}
}

func TestSnippetForUnknownClient(t *testing.T) {
	if _, err := SnippetFor("not-a-client", "/usr/bin/perekat"); err == nil {
		t.Fatal("an unknown client was accepted")
	}
}
