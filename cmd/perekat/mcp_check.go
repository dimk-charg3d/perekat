package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// defaultSelfTestTimeout bounds `perekat mcp test`. A healthy chain answers in
// well under a second; the bound is generous for a loaded machine.
const defaultSelfTestTimeout = 5 * time.Second

// mcpCheck is one step of the self-check.
type mcpCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// mcpCheckResult is the whole self-check, also the --json document.
type mcpCheckResult struct {
	OK            bool       `json:"ok"`
	Client        string     `json:"client,omitempty"`
	Config        string     `json:"config,omitempty"`
	Command       []string   `json:"command,omitempty"`
	Server        string     `json:"server,omitempty"`
	ServerVersion string     `json:"serverVersion,omitempty"`
	Protocol      string     `json:"protocol,omitempty"`
	Tools         int        `json:"tools,omitempty"`
	DurationMS    int64      `json:"durationMs"`
	Checks        []mcpCheck `json:"checks"`
	Error         string     `json:"error,omitempty"`
}

// mcpCheckOptions are the inputs of the self-check.
type mcpCheckOptions struct {
	Client  string
	Timeout time.Duration
}

// runMCPCheck verifies the whole chain: a client config with a perekat entry,
// a runnable binary, and a stdio server that answers initialize and
// tools/list. It needs no daemon, network or device.
func runMCPCheck(opts mcpCheckOptions) (res mcpCheckResult) {
	start := time.Now()
	res.Checks = []mcpCheck{}
	add := func(name string, ok bool, detail string) {
		res.Checks = append(res.Checks, mcpCheck{Name: name, OK: ok, Detail: detail})
		if !ok && res.Error == "" {
			res.Error = name + ": " + detail
		}
	}
	defer func() {
		res.DurationMS = time.Since(start).Milliseconds()
		res.OK = res.Error == ""
	}()

	spec, path, entry, err := findPerekatConfig(opts.Client)
	if err != nil {
		add("config", false, err.Error())
		return
	}
	res.Client, res.Config = spec.name, path
	add("config", true, path)

	argv, err := commandFromMCPEntry(entry)
	if err != nil {
		add("command", false, err.Error())
		return
	}
	res.Command = argv
	add("command", true, strings.Join(argv, " "))

	resolved, err := exec.LookPath(argv[0])
	if err != nil {
		add("binary", false, fmt.Sprintf("%s is not found or not executable: %v", argv[0], err))
		return
	}
	add("binary", true, resolved)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultSelfTestTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	probe, err := probeMCP(ctx, argv)
	if probe.ProtocolVersion != "" {
		res.Server, res.ServerVersion, res.Protocol = probe.ServerName, probe.ServerVersion, probe.ProtocolVersion
		add("initialize", true, fmt.Sprintf("%s %s, protocol %s", probe.ServerName, probe.ServerVersion, probe.ProtocolVersion))
	} else {
		add("initialize", false, err.Error())
		return
	}
	if err != nil {
		add("tools/list", false, err.Error())
		return
	}
	res.Tools = len(probe.Tools)
	add("tools/list", true, fmt.Sprintf("%d tools", len(probe.Tools)))
	return
}

// findPerekatConfig locates the client config that carries a perekat entry.
// With a client name it looks only there; otherwise it walks the known
// clients in order and takes the first configured one.
func findPerekatConfig(name string) (mcpClientSpec, string, any, error) {
	if name != "" {
		spec, ok := lookupMCPClient(name)
		if !ok {
			return mcpClientSpec{}, "", nil, fmt.Errorf("unknown client %q (known: %s)", name, strings.Join(mcpClientNames, ", "))
		}
		path, err := spec.path()
		if err != nil {
			return spec, "", nil, err
		}
		doc, err := readJSONObject(path)
		if errors.Is(err, os.ErrNotExist) {
			return spec, path, nil, fmt.Errorf("%s is not configured; run `perekat mcp install %s`", path, spec.name)
		}
		if err != nil {
			return spec, path, nil, err
		}
		entry, ok := getEntry(doc, spec.entryPath())
		if !ok {
			return spec, path, nil, fmt.Errorf("%s has no perekat MCP server; run `perekat mcp install %s`", path, spec.name)
		}
		return spec, path, entry, nil
	}
	for _, spec := range mcpClients {
		path, err := spec.path()
		if err != nil {
			continue
		}
		doc, err := readJSONObject(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return spec, path, nil, err
		}
		if entry, ok := getEntry(doc, spec.entryPath()); ok {
			return spec, path, entry, nil
		}
	}
	return mcpClientSpec{}, "", nil, errors.New("no perekat MCP configuration found; run `perekat mcp install <client>`")
}

// readJSONObject reads a configuration file that must hold a JSON object.
func readJSONObject(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	doc, ok := root.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must contain a JSON object at the top level, not %T", path, root)
	}
	return doc, nil
}

// commandFromMCPEntry turns a client's perekat entry into an argv. Clients
// write either command+args or one command array (OpenCode).
func commandFromMCPEntry(entry any) ([]string, error) {
	m, ok := entry.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the perekat entry is %T, not an object", entry)
	}
	if url, ok := m["url"].(string); ok && url != "" {
		return nil, fmt.Errorf("the perekat entry is a remote server (%s); mcp test checks a local stdio server", url)
	}
	var argv []string
	switch command := m["command"].(type) {
	case string:
		argv = append(argv, command)
		switch args := m["args"].(type) {
		case nil:
		case []any:
			for _, v := range args {
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf("args contains %T, not a string", v)
				}
				argv = append(argv, s)
			}
		case []string:
			argv = append(argv, args...)
		default:
			return nil, fmt.Errorf("args is %T, not a list of strings", args)
		}
	case []any:
		for _, v := range command {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("command contains %T, not a string", v)
			}
			argv = append(argv, s)
		}
	case []string:
		argv = append(argv, command...)
	case nil:
		return nil, errors.New("the perekat entry has no command")
	default:
		return nil, fmt.Errorf("command is %T, not a string or a list", command)
	}
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("the perekat entry has an empty command")
	}
	return argv, nil
}

// mcpSelfTest is the `perekat mcp test` command.
func mcpSelfTest(args []string) error {
	return mcpSelfTestTo(args, os.Stdout, os.Stderr)
}

// mcpSelfTestTo is mcpSelfTest with explicit output, for tests.
func mcpSelfTestTo(args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("mcp test", flag.ContinueOnError)
	fs.SetOutput(errOut)
	client := fs.String("client", "", "check only this client's configuration")
	jsonOut := fs.Bool("json", false, "print the result as JSON")
	timeout := fs.Duration("timeout", defaultSelfTestTimeout, "how long the server may take to answer")
	if err := errNoSubcommand(parseFlagsAnywhere(fs, args)); err != nil {
		return err
	}
	name := *client
	switch pos := fs.Args(); {
	case len(pos) > 1:
		return fmt.Errorf("usage: perekat mcp test [<client>] [--json]")
	case len(pos) == 1:
		if name != "" && name != pos[0] {
			return fmt.Errorf("client given twice: %q and %q", name, pos[0])
		}
		name = pos[0]
	}
	res := runMCPCheck(mcpCheckOptions{Client: name, Timeout: *timeout})
	if *jsonOut {
		if err := printJSON(out, res); err != nil {
			return err
		}
	} else {
		printMCPCheck(out, res)
	}
	if !res.OK {
		return fmt.Errorf("mcp test failed: %s", res.Error)
	}
	return nil
}

// printMCPCheck renders the self-check for a person.
func printMCPCheck(w io.Writer, res mcpCheckResult) {
	for _, check := range res.Checks {
		mark := "ok  "
		if !check.OK {
			mark = "FAIL"
		}
		if check.Detail == "" {
			fmt.Fprintf(w, "%s %s\n", mark, check.Name)
			continue
		}
		fmt.Fprintf(w, "%s %-11s %s\n", mark, check.Name, check.Detail)
	}
	if res.OK {
		fmt.Fprintf(w, "ok in %d ms\n", res.DurationMS)
	} else {
		fmt.Fprintf(w, "failed in %d ms\n", res.DurationMS)
	}
}
