package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// mcpClientNames are the clients `perekat mcp install` knows, in the order
// they are offered in messages and searched by `perekat mcp test`.
var mcpClientNames = []string{"claude-code", "antigravity", "cursor", "vscode", "opencode"}

// mcpFormat is the shape of a client's configuration document.
type mcpFormat string

const (
	// formatMCPServers is {"mcpServers": {"perekat": {...}}}, used by
	// Claude Code, Antigravity and Cursor.
	formatMCPServers mcpFormat = "mcpServers"
	// formatVSCode is {"servers": {"perekat": {...}}}.
	formatVSCode mcpFormat = "vscode"
	// formatOpenCode is {"mcp": {"servers": {"perekat": {...}}}}.
	formatOpenCode mcpFormat = "opencode"
)

// mcpClientSpec says where and how one client keeps its MCP servers.
type mcpClientSpec struct {
	name      string
	aliases   []string
	format    mcpFormat
	stdioType bool // the entry carries "type": "stdio"
}

var mcpClients = []mcpClientSpec{
	{name: "claude-code", aliases: []string{"claude"}, format: formatMCPServers},
	{name: "antigravity", aliases: []string{"antigravity-ide"}, format: formatMCPServers},
	{name: "cursor", format: formatMCPServers, stdioType: true},
	{name: "vscode", aliases: []string{"vs-code", "code"}, format: formatVSCode, stdioType: true},
	{name: "opencode", format: formatOpenCode},
}

// lookupMCPClient finds a client by name or alias.
func lookupMCPClient(name string) (mcpClientSpec, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, spec := range mcpClients {
		if spec.name == name {
			return spec, true
		}
		for _, alias := range spec.aliases {
			if alias == name {
				return spec, true
			}
		}
	}
	return mcpClientSpec{}, false
}

// path is the configuration file the client reads.
func (s mcpClientSpec) path() (string, error) {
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
	switch s.name {
	case "claude-code":
		return filepath.Join(home, ".claude.json"), nil
	case "antigravity":
		return filepath.Join(home, ".gemini", "config", "mcp_config.json"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "mcp.json"), nil
	case "vscode":
		switch runtime.GOOS {
		case "windows":
			return filepath.Join(appData, "Code", "User", "mcp.json"), nil
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Code", "User", "mcp.json"), nil
		default:
			return filepath.Join(config, "Code", "User", "mcp.json"), nil
		}
	case "opencode":
		return filepath.Join(config, "opencode", "opencode.json"), nil
	}
	return "", fmt.Errorf("unknown client %q", s.name)
}

// entryPath is where the perekat entry lives in the document.
func (s mcpClientSpec) entryPath() []string {
	switch s.format {
	case formatVSCode:
		return []string{"servers", "perekat"}
	case formatOpenCode:
		return []string{"mcp", "servers", "perekat"}
	default:
		return []string{"mcpServers", "perekat"}
	}
}

// entry is the perekat server entry in this client's shape.
func (s mcpClientSpec) entry(executable string) map[string]any {
	if s.format == formatOpenCode {
		return map[string]any{"type": "local", "command": []string{executable, "mcp"}}
	}
	entry := map[string]any{"command": executable, "args": []string{"mcp"}}
	if s.stdioType {
		entry["type"] = "stdio"
	}
	return entry
}

// snippet is the standalone document for `perekat mcp config`.
func (s mcpClientSpec) snippet(executable string) (map[string]any, error) {
	doc := map[string]any{}
	if err := setEntry(doc, s.entryPath(), s.entry(executable)); err != nil {
		return nil, err
	}
	return doc, nil
}

// setEntry sets a nested value, creating objects on the way. It refuses to
// replace a non-object in the middle of the path, so a hand-edited config is
// never silently clobbered.
func setEntry(doc map[string]any, path []string, entry any) error {
	cur := doc
	for _, key := range path[:len(path)-1] {
		next, ok := cur[key]
		if !ok {
			child := map[string]any{}
			cur[key] = child
			cur = child
			continue
		}
		child, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("%q is not an object (%T); fix it or move it aside", key, next)
		}
		cur = child
	}
	cur[path[len(path)-1]] = entry
	return nil
}

// getEntry reads a nested value.
func getEntry(doc map[string]any, path []string) (any, bool) {
	var cur any = doc
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[key]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// mcpInstallResult describes what installing did, or would do with DryRun.
type mcpInstallResult struct {
	Client  string `json:"client"`
	Path    string `json:"path"`
	Status  string `json:"status"` // written, unchanged or dry-run
	Backup  string `json:"backup,omitempty"`
	Content string `json:"content,omitempty"` // only for a dry run
}

// installMCPClient writes (or updates) one client's configuration so that it
// starts `perekat mcp`. An existing file is backed up as <name>.bak before it
// is replaced, and an already correct file is left alone. With dryRun nothing
// is written.
func installMCPClient(name, executable string, dryRun bool) (mcpInstallResult, error) {
	spec, ok := lookupMCPClient(name)
	if !ok {
		return mcpInstallResult{Client: name}, fmt.Errorf("unknown client %q (installable: %s); `perekat mcp config <client>` prints a snippet for other clients",
			name, strings.Join(mcpClientNames, ", "))
	}
	path, err := spec.path()
	if err != nil {
		return mcpInstallResult{Client: spec.name}, err
	}
	res := mcpInstallResult{Client: spec.name, Path: path}

	old, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return res, readErr
	}
	doc := map[string]any{}
	if len(strings.TrimSpace(string(old))) > 0 {
		var root any
		if err := json.Unmarshal(old, &root); err != nil {
			return res, fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
		m, ok := root.(map[string]any)
		if !ok {
			return res, fmt.Errorf("%s must contain a JSON object at the top level, not %T", path, root)
		}
		doc = m
	}
	if err := setEntry(doc, spec.entryPath(), spec.entry(executable)); err != nil {
		return res, fmt.Errorf("%s: %w", path, err)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return res, err
	}
	content := string(data) + "\n"

	// The generated document must be readable before it can replace anything.
	var check map[string]any
	if err := json.Unmarshal([]byte(content), &check); err != nil {
		return res, fmt.Errorf("internal error: generated configuration is not valid JSON: %w", err)
	}

	if dryRun {
		res.Status = "dry-run"
		res.Content = content
		return res, nil
	}
	if readErr == nil && string(old) == content {
		res.Status = "unchanged"
		return res, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return res, err
	}
	if readErr == nil {
		res.Backup = path + ".bak"
		if err := writeFile0600(res.Backup, old); err != nil {
			return res, err
		}
	}
	if err := writeAtomic0600(path, []byte(content)); err != nil {
		return res, err
	}
	res.Status = "written"
	return res, nil
}

// writeFile0600 writes data and makes sure the file stays private.
func writeFile0600(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// writeAtomic0600 writes through a temporary file and renames it, so a crash
// never leaves a half-written configuration.
func writeAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".perekat-mcp-*")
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

// mcpInstall is the `perekat mcp install` command.
func mcpInstall(args []string) error {
	return mcpInstallTo(args, os.Stdout, os.Stderr)
}

// mcpInstallTo is mcpInstall with explicit output, for tests.
func mcpInstallTo(args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("mcp install", flag.ContinueOnError)
	fs.SetOutput(errOut)
	client := fs.String("client", "", "the MCP client to configure")
	dryRun := fs.Bool("dry-run", false, "print the configuration instead of writing it")
	jsonOut := fs.Bool("json", false, "print the result as JSON")
	if err := errNoSubcommand(parseFlagsAnywhere(fs, args)); err != nil {
		return err
	}
	name := *client
	switch pos := fs.Args(); {
	case len(pos) > 1:
		return fmt.Errorf("usage: perekat mcp install <client> [--dry-run] [--json]")
	case len(pos) == 1:
		if name != "" && name != pos[0] {
			return fmt.Errorf("client given twice: %q and %q", name, pos[0])
		}
		name = pos[0]
	}
	if name == "" {
		return fmt.Errorf("usage: perekat mcp install <client> [--dry-run] [--json] (clients: %s)", strings.Join(mcpClientNames, ", "))
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	res, err := installMCPClient(name, exe, *dryRun)
	if err != nil {
		if *jsonOut {
			printJSON(out, map[string]any{"ok": false, "error": err.Error()})
		}
		return err
	}
	if *jsonOut {
		return printJSON(out, res)
	}
	switch res.Status {
	case "dry-run":
		fmt.Fprintf(out, "# %s\n%s", res.Path, res.Content)
	case "unchanged":
		fmt.Fprintf(out, "%s is already configured: %s\n", res.Client, res.Path)
	default:
		fmt.Fprintf(out, "configured %s in %s\n", res.Client, res.Path)
		if res.Backup != "" {
			fmt.Fprintf(out, "backup: %s\n", res.Backup)
		}
	}
	return nil
}
