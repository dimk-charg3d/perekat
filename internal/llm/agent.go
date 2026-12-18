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
	system := a.System
	if system == "" {
		system = DefaultSystemPrompt
	}
	var tools []Tool
	if a.Tools != nil {
		var err error
		tools, err = a.Tools.Tools(ctx)
		if err != nil {
			return "", fmt.Errorf("list tools: %w", err)
		}
	}
	if len(tools) > 0 {
		// A local model without native tool calls can still answer with a
		// text block; the loop below turns it into a call.
		system += "\n\n" + toolCallInstructions
	}
	messages := []Message{SystemMessage(system), UserMessage(question, images...)}
	for step := 0; step < steps; step++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		resp, err := a.Provider.Chat(ctx, Request{Model: a.Model, Messages: messages, Tools: tools}, a.OnText)
		if err != nil {
			return "", err
		}
		if len(resp.Message.ToolCalls) == 0 && len(tools) > 0 {
			if calls, rest := ParseTextToolCalls(resp.Message.Text()); len(calls) > 0 {
				resp.Message.ToolCalls = calls
				resp.Message.Parts = []Part{TextPart(rest)}
			}
		}
		messages = append(messages, resp.Message)
		if len(resp.Message.ToolCalls) == 0 {
			return resp.Message.Text(), nil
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
