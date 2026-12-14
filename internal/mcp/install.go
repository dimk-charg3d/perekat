package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// InstallResult describes what installing did, or would do with DryRun.
type InstallResult struct {
	Client  string
	Path    string
	Content string
	Written bool
	Backup  string
}

// Clients lists the MCP clients `perekat mcp config` knows.
func Clients() []string {
	return []string{"claude-desktop", "claude-code", "opencode", "cursor", "zed", "vscode", "windsurf", "jetbrains", "codex"}
}

// ConfigPath returns the configuration file of a client, or an error when the
// client has no documented file (its settings are edited in the IDE).
func ConfigPath(client string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	appData := os.Getenv("APPDATA")
	if appData == "" {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	switch client {
	case "claude-desktop":
		switch runtime.GOOS {
		case "windows":
			return filepath.Join(appData, "Claude", "claude_desktop_config.json"), nil
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), nil
		default:
			return filepath.Join(config, "Claude", "claude_desktop_config.json"), nil
		}
	case "claude-code":
		return filepath.Join(home, ".claude.json"), nil
	case "opencode":
		return filepath.Join(config, "opencode", "opencode.json"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "mcp.json"), nil
	case "zed":
		switch runtime.GOOS {
		case "windows":
			return filepath.Join(appData, "Zed", "settings.json"), nil
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Zed", "settings.json"), nil
		default:
			return filepath.Join(config, "zed", "settings.json"), nil
		}
	case "vscode":
		return filepath.Join(home, ".copilot", "mcp-config.json"), nil
	case "windsurf":
		if runtime.GOOS == "windows" {
			return filepath.Join(appData, "devin", "mcp_config.json"), nil
		}
		return filepath.Join(config, "devin", "mcp_config.json"), nil
	case "codex":
		return filepath.Join(home, ".codex", "config.toml"), nil
	case "jetbrains":
		return "", errors.New("JetBrains has no documented configuration file: paste the snippet from `perekat mcp config jetbrains` in Settings → Tools → AI Assistant → MCP")
	default:
		return "", fmt.Errorf("unknown client %q (known: %s)", client, strings.Join(Clients(), ", "))
	}
}

// Install writes (or updates) the MCP configuration of a client so that it
// starts `perekat mcp`. An existing file is backed up as <name>.bak first.
// With dryRun nothing is written and the result carries the content.
func Install(client, executable string, dryRun bool) (InstallResult, error) {
	path, err := ConfigPath(client)
	if err != nil {
		return InstallResult{Client: client}, err
	}
	res := InstallResult{Client: client, Path: path}

	old, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return res, readErr
	}

	var content string
	if client == "codex" {
		content, err = mergeTOML(string(old), executable)
	} else {
		content, err = mergeJSON(client, old, executable)
	}
	if err != nil {
		return res, err
	}
	res.Content = content
	if dryRun {
		return res, nil
	}
	if string(old) == content {
		return res, nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return res, err
	}
	if readErr == nil {
		res.Backup = path + ".bak"
		if err := os.WriteFile(res.Backup, old, 0o600); err != nil {
			return res, err
		}
	}
	if err := writeFileAtomic(path, []byte(content)); err != nil {
		return res, err
	}
	res.Written = true
	return res, nil
}

// mergeJSON inserts the client's server entry into an existing document.
func mergeJSON(client string, old []byte, executable string) (string, error) {
	snippet, err := SnippetFor(client, executable)
	if err != nil {
		return "", err
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(snippet), &entry); err != nil {
		return "", err
	}
	doc := map[string]any{}
	if len(strings.TrimSpace(string(old))) > 0 {
		if err := json.Unmarshal(old, &doc); err != nil {
			return "", fmt.Errorf("%s is not valid JSON: %w", client, err)
		}
	}
	mergeMaps(doc, entry)
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}

// mergeMaps deep-merges src into dst.
func mergeMaps(dst, src map[string]any) {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			if dv, ok := dst[k].(map[string]any); ok {
				mergeMaps(dv, sv)
				continue
			}
		}
		dst[k] = v
	}
}

// mergeTOML replaces the [mcp_servers.perekat] table or appends it.
func mergeTOML(old, executable string) (string, error) {
	snippet, err := SnippetFor("codex", executable)
	if err != nil {
		return "", err
	}
	const header = "[mcp_servers.perekat]"
	lines := strings.Split(old, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != header {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if strings.HasPrefix(strings.TrimSpace(lines[j]), "[") {
				end = j
				break
			}
		}
		newLines := append(append(append([]string{}, lines[:i]...), strings.Split(strings.TrimRight(snippet, "\n"), "\n")...), lines[end:]...)
		return strings.Join(newLines, "\n"), nil
	}
	if old != "" && !strings.HasSuffix(old, "\n") {
		old += "\n"
	}
	return old + "\n" + snippet, nil
}

// writeFileAtomic writes through a temporary file and renames it, so a crash
// never leaves a half-written configuration.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".perekat-mcp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
