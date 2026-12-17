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

	tools := askTools(ctx, flags.device)
	ai, err := app.NewLocalAI(ctx, app.AgentConfig{
		Endpoint: flags.endpoint,
		Model:    flags.model,
		AllowLAN: flags.allowLAN,
		Timeout:  flags.timeout,
	}, tools)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "perekat: %s on %s\n", ai.Model, ai.Provider.BaseURL())
	answer, err := ai.Ask(ctx, question, nil, func(s string) { fmt.Print(s) })
	if err != nil {
		return err
	}
	if !strings.HasSuffix(answer, "\n") {
		fmt.Println()
	}
	return nil
}

// askTools opens the daemon's MCP tools for one question. Tools are optional:
// without a daemon the model still answers, and the reason is printed.
func askTools(ctx context.Context, device string) llm.ToolRunner {
	client, err := ipc.NewClient()
	if err != nil {
		fmt.Fprintln(os.Stderr, "perekat: tools are off:", err)
		return nil
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tools, err := app.OpenMCPTools(ctx, mcp.NewClient(client), log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "perekat: tools are off: the daemon is not reachable")
		return nil
	}
	// The caller closes the session through the returned runner; a wrapped
	// runner keeps the close method reachable only through the original, so
	// close it when the context ends.
	go func() {
		<-ctx.Done()
		_ = tools.Close()
	}()
	return app.WithDevice(tools, device)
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
	for _, line := range lines {
		fmt.Println(line)
	}
	return err
}

// doctorReport finds local model servers and checks the wanted model.
func doctorReport(ctx context.Context, cfg app.AgentConfig) ([]string, error) {
	endpoints, err := app.LocalEndpoints(ctx, cfg)
	if err != nil {
		return []string{"local AI: " + err.Error()}, err
	}
	lines := []string{"local AI:"}
	for _, ep := range endpoints {
		lines = append(lines, fmt.Sprintf("  %-6s %s  %s", ep.Kind, ep.BaseURL, modelLine(ep.Models)))
	}
	if cfg.Model != "" {
		found := false
		for _, ep := range endpoints {
			for _, name := range ep.Models {
				if name == cfg.Model {
					found = true
				}
			}
		}
		if !found {
			return lines, fmt.Errorf("model %q is not served; available: %s", cfg.Model, allModels(endpoints))
		}
		lines = append(lines, "model: "+cfg.Model+" is ready")
		return lines, nil
	}
	if ep, model, err := app.PickModel(endpoints, ""); err == nil {
		lines = append(lines, fmt.Sprintf("ready: %s on %s", model, ep.BaseURL))
	} else {
		lines = append(lines, "ready: no")
	}
	return lines, nil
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
