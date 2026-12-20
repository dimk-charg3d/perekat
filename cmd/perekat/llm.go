package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/app"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
)

// askFlags are the options of "perekat ask".
type askFlags struct {
	device   string
	model    string
	endpoint string
	allowLAN bool
	timeout  time.Duration
}

// askCommand asks a local model a question, with the daemon's MCP tools when
// the daemon is running.
func askCommand(args []string) error {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var flags askFlags
	fs.StringVar(&flags.device, "device", "", "the device the question is about")
	fs.StringVar(&flags.model, "model", "", "the model to use")
	fs.StringVar(&flags.endpoint, "endpoint", "", "the local model server, e.g. http://127.0.0.1:8080")
	fs.BoolVar(&flags.allowLAN, "allow-lan", false, "allow a model server outside this machine")
	fs.DurationVar(&flags.timeout, "timeout", app.DefaultAskTimeout, "how long to wait for the answer")
	asJSON := fs.Bool("json", false, "print one JSON document instead of the streamed answer")
	if err := fs.Parse(args); err != nil {
		return err
	}
	question := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if question == "" {
		return fmt.Errorf(`usage: perekat ask [-device <id>] [-model <name>] "<question>"`)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, flags.timeout)
	defer cancel()

	tools, profile := askTools(ctx, flags.device)
	ai, err := app.NewLocalAI(ctx, app.AgentConfig{
		Endpoint: flags.endpoint,
		Model:    flags.model,
		AllowLAN: flags.allowLAN,
		Timeout:  flags.timeout,
	}, tools)
	if err != nil {
		return err
	}
	hinted := false
	ai.OnToolResult = func(call llm.ToolCall, text string, err error) {
		if err == nil || hinted {
			return
		}
		hint := toolRefusalHint(profile, err.Error())
		if hint == "" {
			return
		}
		hinted = true
		fmt.Fprintln(os.Stderr, hint)
	}
	fmt.Fprintf(os.Stderr, "perekat: %s on %s\n", ai.Model, ai.Provider.BaseURL())
	answer, err := ai.Ask(ctx, question, nil, func(s string) {
		if !*asJSON {
			fmt.Print(s)
		}
	})
	if *asJSON {
		return emitJSON("ask", map[string]any{
			"question": question, "answer": answer, "model": ai.Model,
		}, err)
	}
	if err != nil {
		return err
	}
	if !strings.HasSuffix(answer, "\n") {
		fmt.Println()
	}
	return nil
}

// askTools opens the daemon's MCP tools for one question and reports the
// access profile in force. Tools are optional: without a daemon the model
// still answers, and the reason is printed. The profile is "" when it could
// not be read.
func askTools(ctx context.Context, device string) (llm.ToolRunner, string) {
	client, err := ipc.NewClient()
	if err != nil {
		fmt.Fprintln(os.Stderr, "perekat: tools are off:", err)
		return nil, ""
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tools, err := app.OpenMCPTools(ctx, mcp.NewClient(client), log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "perekat: tools are off: the daemon is not reachable")
		return nil, ""
	}
	profile := ""
	if p, err := client.AgentPolicy(ctx); err == nil {
		profile = p.Profile
	}
	// The caller closes the session through the returned runner; a wrapped
	// runner keeps the close method reachable only through the original, so
	// close it when the context ends.
	go func() {
		<-ctx.Done()
		_ = tools.Close()
	}()
	return app.WithDevice(tools, device), profile
}

// toolRefusalHint explains a tool refusal that comes from a read-only policy.
// It returns "" when the message is not such a refusal.
func toolRefusalHint(profile, message string) string {
	if profile != string(agentpolicy.ProfileReadOnly) {
		return ""
	}
	lower := strings.ToLower(message)
	refused := false
	for _, mark := range []string{"not authorized", "workspace profile", "read-only", "forbidden", "permission denied"} {
		if strings.Contains(lower, mark) {
			refused = true
			break
		}
	}
	if !refused {
		return ""
	}
	return `perekat: hint: the daemon is in the read-only profile, so it refused the tool.
  Switch to the workspace profile and ask again:
    perekat agent policy workspace
  (or in the interface: Agents → Access policy → Workspace)`
}

// llmCommand dispatches "perekat llm".
func llmCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: perekat llm doctor [-model <name>] [-endpoint <url>] [-allow-lan]")
	}
	switch args[0] {
	case "doctor":
		return llmDoctor(args[1:])
	}
	return fmt.Errorf("unknown llm command %q (want doctor)", args[0])
}

// llmDoctor prints the local model servers that answer.
func llmDoctor(args []string) error {
	fs := flag.NewFlagSet("llm doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var flags askFlags
	fs.StringVar(&flags.model, "model", "", "check that this model is served")
	fs.StringVar(&flags.endpoint, "endpoint", "", "check this server instead of the usual local ports")
	fs.BoolVar(&flags.allowLAN, "allow-lan", false, "allow a model server outside this machine")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lines, err := doctorReport(ctx, app.AgentConfig{
		Endpoint: flags.endpoint,
		Model:    flags.model,
		AllowLAN: flags.allowLAN,
	})
	if *asJSON {
		return emitJSON("llm doctor", map[string]any{"ok": err == nil, "lines": lines}, err)
	}
	for _, line := range lines {
		fmt.Println(line)
	}
	return err
}

// doctorReport finds local model servers and checks the wanted model. Each
// server is shown with its address, what its API can do and the models it
// serves; the chosen model gets the capabilities the server reports.
func doctorReport(ctx context.Context, cfg app.AgentConfig) ([]string, error) {
	endpoints, err := app.LocalEndpoints(ctx, cfg)
	if err != nil {
		return []string{
			"local AI: " + err.Error(),
			"hint: start Ollama or LM Studio, or pass -endpoint http://127.0.0.1:1234",
		}, err
	}
	lines := []string{"local AI:"}
	for _, ep := range endpoints {
		lines = append(lines, endpointLines(ep)...)
	}
	if cfg.Model != "" {
		var chosen *llm.Endpoint
		name := cfg.Model
		for i := range endpoints {
			for _, served := range endpoints[i].Models {
				if served == cfg.Model {
					chosen = &endpoints[i]
				} else if strings.HasPrefix(served, cfg.Model+":") {
					chosen, name = &endpoints[i], served
				}
			}
		}
		if chosen == nil {
			return lines, fmt.Errorf("model %q is not served; available: %s", cfg.Model, allModels(endpoints))
		}
		lines = append(lines, fmt.Sprintf("model: %s is ready on %s", name, chosen.BaseURL))
		lines = append(lines, capabilityLines(ctx, cfg, *chosen, name)...)
		return lines, nil
	}
	if ep, model, err := app.PickModel(endpoints, ""); err == nil {
		lines = append(lines, fmt.Sprintf("ready: %s on %s", model, ep.BaseURL))
		lines = append(lines, capabilityLines(ctx, cfg, ep, model)...)
	} else {
		lines = append(lines, "ready: no")
	}
	return lines, nil
}

// endpointLines renders one discovered server: its API family, address, what
// that API supports and the models it serves.
func endpointLines(ep llm.Endpoint) []string {
	return []string{
		fmt.Sprintf("  %-6s %s", ep.Kind, ep.BaseURL),
		"         api:    " + apiLine(ep.Kind),
		"         models: " + modelLine(ep.Models),
	}
}

// apiLine names what one API family can carry.
func apiLine(kind llm.Kind) string {
	if kind == llm.KindOllama {
		return "native /api/chat: streaming, tool calls, images"
	}
	return "OpenAI-compatible /v1/chat/completions: SSE streaming, tool calls, image_url"
}

// capabilityLines reports what the server says about the chosen model. An
// OpenAI-compatible server has no such endpoint, so it says so honestly.
func capabilityLines(ctx context.Context, cfg app.AgentConfig, ep llm.Endpoint, model string) []string {
	provider, err := app.NewProvider(ep.Kind, ep.BaseURL, cfg)
	if err != nil {
		return nil
	}
	desc, ok := provider.(llm.ModelDescriber)
	if !ok {
		return []string{"  capabilities: not reported by this server; vision and tools depend on the loaded model"}
	}
	caps, err := desc.Capabilities(ctx, model)
	if err != nil {
		return []string{"  capabilities: unknown (" + err.Error() + ")"}
	}
	if len(caps) == 0 {
		return []string{"  capabilities: none reported"}
	}
	lines := []string{"  capabilities: " + strings.Join(caps, ", ")}
	if !hasCapability(caps, "tools") {
		lines = append(lines, "  note: no native tool calls; ask falls back to <tool_call> text blocks")
	}
	return lines
}

// hasCapability reports whether a server listed one capability.
func hasCapability(caps []string, want string) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}

// modelLine renders the models of one endpoint.
func modelLine(models []string) string {
	if len(models) == 0 {
		return "(no models loaded)"
	}
	return strings.Join(models, ", ")
}

// allModels joins every served model name.
func allModels(endpoints []llm.Endpoint) string {
	var names []string
	for _, ep := range endpoints {
		names = append(names, ep.Models...)
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
