package main

import (
	"strings"
	"testing"
)

// topLevelCommands is what main.go dispatches. Keeping it here makes a new
// command fail this test until completion knows about it too.
var topLevelCommands = []string{
	"version", "daemon", "phone", "devices", "doctor", "refresh", "pair",
	"unpair", "remote", "send", "run", "commands", "relay", "ping", "ring",
	"screen", "gesture", "batch", "macro", "mcp", "ask", "llm", "agent",
	"token", "audit", "config", "profile", "completion",
}

func TestCompletionCoversEveryCommand(t *testing.T) {
	known := map[string]bool{}
	for _, c := range cliCommands {
		known[c.Name] = true
	}
	for _, name := range topLevelCommands {
		if !known[name] {
			t.Errorf("command %q is missing from cliCommands", name)
		}
	}
	for name := range known {
		found := false
		for _, want := range topLevelCommands {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Errorf("cliCommands has %q, which main.go does not dispatch (or the list is stale)", name)
		}
	}
}

func TestCompletionScripts(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		script, err := completionScript(shell)
		if err != nil {
			t.Fatalf("%s: %v", shell, err)
		}
		for _, name := range topLevelCommands {
			if !strings.Contains(script, name) {
				t.Errorf("%s completion does not mention %q", shell, name)
			}
		}
		if !strings.Contains(script, "perekat") {
			t.Errorf("%s completion does not name the program", shell)
		}
	}
}

func TestCompletionSubcommandsAndFlags(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		script, err := completionScript(shell)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range []string{"status", "record", "issue", "verify", "validate", "policy"} {
			if !strings.Contains(script, word) {
				t.Errorf("%s completion does not offer %q", shell, word)
			}
		}
	}
	bash, _ := completionScript("bash")
	if !strings.Contains(bash, "--json") {
		t.Error("bash completion does not offer --json")
	}
}

func TestCompletionUnknownShell(t *testing.T) {
	_, err := completionScript("powershell")
	if err == nil || !strings.Contains(err.Error(), "bash, zsh or fish") {
		t.Fatalf("error = %v", err)
	}
	if err := completionCommand(nil); err == nil {
		t.Fatal("completion without a shell succeeded")
	}
}
