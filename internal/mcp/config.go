package mcp

import (
	"encoding/json"
	"fmt"
)

// SnippetFor returns the configuration entry that makes one MCP client start
// `perekat mcp`. executable is the absolute path of the perekat binary.
//
// The shapes come from docs/superpowers/specs/mcp-clients.md: most clients
// share the "mcpServers" object, OpenCode nests it under "mcp.servers", Zed
// calls it "context_servers", and Codex reads TOML.
func SnippetFor(client, executable string) (string, error) {
	stdio := map[string]any{"command": executable, "args": []string{"mcp"}}
	var doc any
	switch client {
	case "claude-desktop", "claude-code", "vscode", "windsurf", "jetbrains":
		doc = map[string]any{"mcpServers": map[string]any{"perekat": stdio}}
	case "cursor":
		doc = map[string]any{"mcpServers": map[string]any{"perekat": map[string]any{
			"type": "stdio", "command": executable, "args": []string{"mcp"},
		}}}
	case "opencode":
		doc = map[string]any{"mcp": map[string]any{"servers": map[string]any{"perekat": map[string]any{
			"type": "local", "command": []string{executable, "mcp"},
		}}}}
	case "zed":
		doc = map[string]any{"context_servers": map[string]any{"perekat": map[string]any{
			"command": executable, "args": []string{"mcp"}, "env": map[string]any{},
		}}}
	case "codex":
		return fmt.Sprintf("[mcp_servers.perekat]\ncommand = %q\nargs = [\"mcp\"]\n", executable), nil
	default:
		return "", fmt.Errorf("unknown client %q (known: claude-desktop, claude-code, opencode, cursor, zed, vscode, windsurf, jetbrains, codex)", client)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}
