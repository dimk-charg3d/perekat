package llm

import (
	"context"
	"fmt"
)

// DefaultSystemPrompt tells the model what it is and which tools it may use.
const DefaultSystemPrompt = "You are Perekat's local assistant; you may look at the PC/tablet screen via perekat_screen_capture, read the UI tree, and with permission scroll the screen."

// DefaultMaxSteps bounds one agent run when no limit is set.
const DefaultMaxSteps = 8

// ToolResult is what a tool returned: text and, for vision tools, images.
type ToolResult struct {
	Text   string
	Images []Image
}

// ToolRunner executes the tools the model asks for. Implementations decide
// what is allowed; the agent loop only relays their answer.
type ToolRunner interface {
	// Tools lists the tools available for this run.
	Tools(ctx context.Context) ([]Tool, error)
	// Call runs one tool and returns its answer.
	Call(ctx context.Context, name, arguments string) (ToolResult, error)
}

// Agent runs a bounded conversation with tool calls.
type Agent struct {
	Provider Provider
	// Model is the model name sent with every request.
	Model string
	// Tools may be nil: the agent then answers without tools.
	Tools ToolRunner
	// MaxSteps bounds the model turns. Zero means DefaultMaxSteps.
	MaxSteps int
	// System replaces DefaultSystemPrompt when set.
	System string
	// OnText receives streamed answer text.
	OnText func(string)
	// OnToolCall is told before a tool runs.
	OnToolCall func(ToolCall)
	// OnToolResult is told after a tool ran.
	OnToolResult func(ToolCall, string, error)

	// Fallbacks are extra local targets tried when Provider times out or is
	// rate limited. They are appended after the primary model.
	Fallbacks []Target
	// ChainOptions tune the fallback behavior; they are ignored when
	// Fallbacks is empty.
	ChainOptions ChainOptions
	// Budget bounds the tokens of this session. Nil is unlimited.
	Budget *Budget
	// Cache memoizes the system prompt and tool list across steps and runs.
	Cache *PromptCache
	// ToolsKey identifies the tool list in Cache. Empty disables tool
	// caching; the prompt is cached either way.
	ToolsKey string
}

// provider returns the provider to talk to, with the fallback chain wrapped
// around it when backups are configured.
func (a *Agent) provider() Provider {
	if len(a.Fallbacks) == 0 {
		return a.Provider
	}
	targets := make([]Target, 0, 1+len(a.Fallbacks))
	targets = append(targets, Target{Name: "primary", Provider: a.Provider, Model: a.Model})
	for _, t := range a.Fallbacks {
		if t.Provider != nil {
			targets = append(targets, t)
		}
	}
	if len(targets) == 1 {
		return a.Provider
	}
	return NewChain(targets, a.ChainOptions)
}

// tools lists the tools of this run, through the cache when one is set.
func (a *Agent) toolList(ctx context.Context) ([]Tool, error) {
	if a.Tools == nil {
		return nil, nil
	}
	if a.Cache != nil && a.ToolsKey != "" {
		return a.Cache.Tools(ctx, a.ToolsKey, a.Tools.Tools)
	}
	return a.Tools.Tools(ctx)
}

// systemPrompt renders the instructions, reusing the cached prefix.
func (a *Agent) systemPrompt(tools []Tool) string {
	system := a.System
	if system == "" {
		system = DefaultSystemPrompt
	}
	if len(tools) == 0 {
		return system
	}
	if a.Cache != nil {
		return a.Cache.System(system, tools)
	}
	// A local model without native tool calls can still answer with a text
	// block; the loop below turns it into a call.
	return system + "\n\n" + toolCallInstructions
}

// Ask runs the loop until the model answers without a tool call or the step
// limit is reached. The question may carry images for a vision model.
func (a *Agent) Ask(ctx context.Context, question string, images ...Image) (string, error) {
	if a.Provider == nil {
		return "", fmt.Errorf("no local model provider")
	}
	if a.Model == "" {
		return "", fmt.Errorf("no model selected")
	}
	steps := a.MaxSteps
	if steps <= 0 {
		steps = DefaultMaxSteps
	}
	provider := a.provider()
	tools, err := a.toolList(ctx)
	if err != nil {
		return "", fmt.Errorf("list tools: %w", err)
	}
	messages := []Message{SystemMessage(a.systemPrompt(tools)), UserMessage(question, images...)}
	for step := 0; step < steps; step++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := a.Budget.Check(); err != nil {
			return "", err
		}
		resp, err := provider.Chat(ctx, Request{Model: a.Model, Messages: messages, Tools: tools}, a.OnText)
		if err != nil {
			return "", err
		}
		if len(resp.Message.ToolCalls) == 0 && len(tools) > 0 {
			if calls, rest := ParseTextToolCallsFor(a.Model, resp.Message.Text()); len(calls) > 0 {
				resp.Message.ToolCalls = calls
				resp.Message.Parts = []Part{TextPart(rest)}
			}
		}
		usage := resp.Usage
		if usage.TotalTokens <= 0 {
			// A server that reports nothing is charged by estimate, so the
			// budget still holds.
			usage.TotalTokens = EstimateTokens(messages) + EstimateTokens([]Message{resp.Message})
		}
		messages = append(messages, resp.Message)
		budgetErr := a.Budget.Charge(usage)
		if len(resp.Message.ToolCalls) == 0 {
			return resp.Message.Text(), nil
		}
		if budgetErr != nil {
			return "", budgetErr
		}
		// The budget may be exactly spent: the tool the model just asked
		// for does not run, so a session cannot loop on screen -> tap ->
		// screen after its last token.
		if err := a.Budget.Check(); err != nil {
			return "", err
		}
		if a.Tools == nil {
			return "", fmt.Errorf("the model asked for tool %q, but no tools are available", resp.Message.ToolCalls[0].Name)
		}
		for _, call := range resp.Message.ToolCalls {
			if a.OnToolCall != nil {
				a.OnToolCall(call)
			}
			result, err := a.Tools.Call(ctx, call.Name, call.Arguments)
			if a.OnToolResult != nil {
				a.OnToolResult(call, result.Text, err)
			}
			content := result.Text
			if err != nil {
				content = "error: " + err.Error()
			}
			messages = append(messages, ToolMessage(call, content))
			// Tool messages carry text only, so pictures a tool returned
			// follow as a user message the vision model can see.
			if len(result.Images) > 0 {
				parts := []Part{TextPart(fmt.Sprintf("Image returned by %s:", call.Name))}
				for _, img := range result.Images {
					parts = append(parts, ImagePart(img.MIME, img.Data))
				}
				messages = append(messages, Message{Role: RoleUser, Parts: parts})
			}
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
	}
	return "", fmt.Errorf("the model did not answer within %d steps", steps)
}
