package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/mcp"
)

// mcpCommand serves the device network as MCP tools over stdio or HTTP,
// manages client configurations, or checks the daemon connection with
// "doctor". During an MCP session standard output carries only JSON-RPC
// messages.
func mcpCommand(args []string) error {
	// Subcommands that need no daemon.
	if len(args) > 0 {
		switch args[0] {
		case "config":
			return mcpConfig(args[1:])
		case "install":
			return mcpInstall(args[1:])
		case "test":
			return mcpSelfTest(args[1:])
		}
	}

	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	httpAddr := fs.String("http", "", "serve MCP over Streamable HTTP on this localhost address, e.g. 127.0.0.1:8717")
	asJSON := fs.Bool("json", false, "print one JSON document (with doctor)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	if fs.NArg() == 1 && fs.Arg(0) == "doctor" {
		path, _ := ipc.SocketPath()
		list, err := client.Devices()
		if *asJSON {
			return emitJSON("mcp doctor", map[string]any{
				"socket": path, "reachable": err == nil, "devices": len(list),
			}, err)
		}
		fmt.Println("socket:", path)
		if err != nil {
			return err
		}
		fmt.Printf("daemon: reachable, %d device(s)\n", len(list))
		return nil
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: perekat mcp [--http ADDR] | doctor | config <client> | install <client> [--dry-run] | test")
	}

	server := mcp.New(mcp.NewClient(client))
	if *httpAddr == "" {
		return server.Run(context.Background())
	}
	if !strings.Contains(*httpAddr, ":") {
		return fmt.Errorf("--http wants an address like 127.0.0.1:8717 (host:port)")
	}
	dir, err := identity.Dir()
	if err != nil {
		return err
	}
	token, err := mcp.LoadToken(dir)
	if err != nil {
		return err
	}
	// A hint for the person starting it; stdout stays free of MCP traffic and
	// the token itself never reaches the terminal or a log.
	fmt.Fprint(os.Stderr, mcp.HTTPHint(*httpAddr, dir))
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	return server.RunHTTP(context.Background(), *httpAddr, token, log)
}

// mcpConfig prints the configuration entry of one client.
func mcpConfig(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: perekat mcp config <client>")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	snippet, err := mcpSnippet(args[0], exe)
	if err != nil {
		return err
	}
	fmt.Print(snippet)
	return nil
}

// mcpSnippet renders the entry for a client. The clients this command can
// install are rendered here, with their current document shapes; the rest
// keep the shapes of the mcp package.
func mcpSnippet(client, executable string) (string, error) {
	spec, ok := lookupMCPClient(client)
	if !ok {
		return mcp.SnippetFor(client, executable)
	}
	doc, err := spec.snippet(executable)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}

// parseFlagsAnywhere lets flags come before or after positional arguments,
// which the flag package alone does not do: it stops at the first argument.
func parseFlagsAnywhere(fs *flag.FlagSet, args []string) error {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			positional = append(positional, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		flags = append(flags, a)
		if f := fs.Lookup(name); f != nil && !strings.Contains(a, "=") && !isBoolFlag(f.Value) && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return fs.Parse(append(flags, positional...))
}

// isBoolFlag reports whether a flag value is a boolean switch.
func isBoolFlag(v flag.Value) bool {
	b, ok := v.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// printJSON writes one indented JSON document.
func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// errNoSubcommand keeps the flag package's help from becoming an error.
func errNoSubcommand(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}
