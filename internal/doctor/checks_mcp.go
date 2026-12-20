package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/charg3d/perekat/internal/mcp"
)

// checkMCPConfig verifies the perekat entry of every MCP client that already
// has a configuration file. It never creates a configuration for a client
// that is not in use. A stale entry is rewritten through mcp.Install, which
// backs the old file up; an invalid JSON file is only reported.
func checkMCPConfig(ctx context.Context, env *Env) result {
	res := newResult("mcp-config")
	exe, err := env.executable()
	if err != nil {
		return res.finish(StatusFail, "cannot tell the perekat binary path: %v", err)
	}
	var configured, stale, invalid []string
	for _, client := range mcp.Clients() {
		path, err := env.mcpConfigPath(client)
		if err != nil {
			continue // JetBrains has no configuration file.
		}
		if _, err := env.stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			invalid = append(invalid, client)
			res.detail(client, err.Error())
			continue
		}
		configured = append(configured, client)
		data, err := env.readFile(path)
		if err != nil {
			invalid = append(invalid, client)
			res.detail(client, err.Error())
			continue
		}
		if client == "codex" {
			text := string(data)
			switch {
			case !strings.Contains(text, "[mcp_servers.perekat]"):
				stale = append(stale, client)
				res.detail(client, "no perekat entry")
			case !strings.Contains(text, exe) || !strings.Contains(text, `args = ["mcp"]`):
				stale = append(stale, client)
				res.detail(client, "the entry is not `perekat mcp`")
			default:
				res.detail(client, "ok")
			}
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			invalid = append(invalid, client)
			res.detail(client, "invalid JSON: "+err.Error())
			continue
		}
		argv, ok := perekatCommand(doc, client)
		switch {
		case !ok:
			stale = append(stale, client)
			res.detail(client, "no perekat entry")
		case !commandMatches(argv, exe):
			stale = append(stale, client)
			res.detail(client, "the entry runs "+strings.Join(argv, " "))
		default:
			res.detail(client, "ok")
		}
	}

	if len(invalid) > 0 {
		return res.finish(StatusFail, "%d MCP configuration(s) cannot be read: %s", len(invalid), strings.Join(invalid, ", ")).
			withFix("fix the JSON by hand: `perekat mcp config <client>` shows the wanted entry")
	}
	if len(stale) > 0 {
		res.repair = func(ctx context.Context, env *Env) error {
			for _, client := range stale {
				if _, err := env.installMCP(client, exe, false); err != nil {
					return err
				}
			}
			return nil
		}
		fixes := make([]string, 0, len(stale))
		for _, client := range stale {
			fixes = append(fixes, "perekat mcp install "+client)
		}
		return res.finish(StatusWarn, "%d MCP configuration(s) are stale: %s", len(stale), strings.Join(stale, ", ")).
			withFix(strings.Join(fixes, "; "))
	}
	if len(configured) == 0 {
		return res.finish(StatusSkipped, "no MCP client configuration found")
	}
	return res.finish(StatusOK, "%d MCP configuration(s) are current", len(configured))
}

// perekatCommand extracts the command line of the perekat entry, whatever
// shape a client uses.
func perekatCommand(doc map[string]any, client string) ([]string, bool) {
	var entry any
	switch client {
	case "opencode":
		entry = nested(doc, "mcp", "servers", "perekat")
	case "zed":
		entry = nested(doc, "context_servers", "perekat")
	default:
		entry = nested(doc, "mcpServers", "perekat")
	}
	entryMap, ok := entry.(map[string]any)
	if !ok {
		return nil, false
	}
	switch command := entryMap["command"].(type) {
	case string:
		argv := []string{command}
		if args, ok := entryMap["args"].([]any); ok {
			for _, arg := range args {
				if s, ok := arg.(string); ok {
					argv = append(argv, s)
				}
			}
		}
		return argv, true
	case []any:
		var argv []string
		for _, arg := range command {
			if s, ok := arg.(string); ok {
				argv = append(argv, s)
			}
		}
		return argv, len(argv) > 0
	}
	return nil, false
}

// nested walks a JSON object.
func nested(doc map[string]any, keys ...string) any {
	var current any = doc
	for _, key := range keys {
		m, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = m[key]
	}
	return current
}

// commandMatches reports whether argv runs exe with the mcp subcommand.
func commandMatches(argv []string, exe string) bool {
	if len(argv) == 0 || argv[0] != exe {
		return false
	}
	for _, arg := range argv[1:] {
		if arg == "mcp" {
			return true
		}
	}
	return false
}
