package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Ollama talks to the native API of Ollama: /api/chat and /api/tags.
type Ollama struct {
	base string
	http *http.Client
}

// NewOllama builds a client. baseURL is the server root, for example
// http://127.0.0.1:11434.
func NewOllama(baseURL string, opts Options) (*Ollama, error) {
	base, err := ValidateBaseURL(baseURL, opts.AllowLAN)
	if err != nil {
		return nil, err
	}
	return &Ollama{base: base, http: opts.client()}, nil
}

// Kind implements Provider.
func (o *Ollama) Kind() Kind { return KindOllama }

// BaseURL implements Provider.
func (o *Ollama) BaseURL() string { return o.base }

// Models lists the models the server has pulled.
func (o *Ollama) Models(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, statusError("ollama", resp)
	}
	var out struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	models := make([]string, 0, len(out.Models))
	for _, m := range out.Models {
		name := m.Name
		if name == "" {
			name = m.Model
		}
		if name != "" {
			models = append(models, name)
		}
	}
	return models, nil
}

// Capabilities asks the server what a model can do: "completion", "vision",
// "tools" and so on. It implements ModelDescriber.
func (o *Ollama) Capabilities(ctx context.Context, model string) ([]string, error) {
	body, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/show", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, statusError("ollama", resp)
	}
	var out struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	return out.Capabilities, nil
}

// Chat implements Provider.
func (o *Ollama) Chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	stream := onText != nil
	body, err := json.Marshal(toOllamaRequest(req, stream))
	if err != nil {
		return Response{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(httpReq)
	if err != nil {
		return Response{}, fmt.Errorf("ollama: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Response{}, statusError("ollama", resp)
	}
	if stream {
		return parseOllamaStream(resp.Body, onText)
	}
	return parseOllamaAnswer(resp.Body)
}

// --- wire types -------------------------------------------------------------

type olRequest struct {
	Model    string         `json:"model"`
	Messages []olMessage    `json:"messages"`
	Tools    []oaTool       `json:"tools,omitempty"`
	Stream   bool           `json:"stream"`
	Options  map[string]any `json:"options,omitempty"`
}

type olMessage struct {
	Role      string       `json:"role"`
	Content   string       `json:"content"`
	Images    []string     `json:"images,omitempty"`
	ToolCalls []olToolCall `json:"tool_calls,omitempty"`
	ToolName  string       `json:"tool_name,omitempty"`
}

type olToolCall struct {
	Function olFunction `json:"function"`
}

type olFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// toOllamaRequest converts a request to the Ollama wire format.
func toOllamaRequest(req Request, stream bool) olRequest {
	out := olRequest{Model: req.Model, Stream: stream}
	if req.Temperature != nil || req.MaxTokens > 0 {
		out.Options = map[string]any{}
		if req.Temperature != nil {
			out.Options["temperature"] = *req.Temperature
		}
		if req.MaxTokens > 0 {
			out.Options["num_predict"] = req.MaxTokens
		}
	}
	for _, m := range req.Messages {
		om := olMessage{Role: string(m.Role), Content: m.Text()}
		for _, img := range m.Images() {
			om.Images = append(om.Images, base64.StdEncoding.EncodeToString(img.Data))
		}
		for _, call := range m.ToolCalls {
			args := call.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			om.ToolCalls = append(om.ToolCalls, olToolCall{Function: olFunction{Name: call.Name, Arguments: json.RawMessage(args)}})
		}
		if m.Role == RoleTool {
			om.ToolName = m.ToolName
		}
		out.Messages = append(out.Messages, om)
	}
	for _, t := range req.Tools {
		schema := t.Schema
		if strings.TrimSpace(schema) == "" {
			schema = `{"type":"object","properties":{}}`
		}
		out.Tools = append(out.Tools, oaTool{
			Type:     "function",
			Function: oaToolDef{Name: t.Name, Description: t.Description, Parameters: json.RawMessage(schema)},
		})
	}
	return out
}

// olAnswer is one answer or stream chunk.
type olAnswer struct {
	Model   string    `json:"model"`
	Message olMessage `json:"message"`
	Done    bool      `json:"done"`
	// DoneReason is "stop", "length" and so on.
	DoneReason      string `json:"done_reason"`
	PromptEvalCount int    `json:"prompt_eval_count"`
	EvalCount       int    `json:"eval_count"`
	Error           string `json:"error"`
}

// answer converts a wire answer to a Response, numbering the tool calls.
func (a olAnswer) answer(first int) Response {
	msg := Message{Role: RoleAssistant}
	if a.Message.Content != "" {
		msg.Parts = []Part{TextPart(a.Message.Content)}
	}
	for i, tc := range a.Message.ToolCalls {
		args := string(tc.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{
			ID:        fmt.Sprintf("ollama-%d", first+i),
			Name:      tc.Function.Name,
			Arguments: args,
		})
	}
	return Response{
		Model:      a.Model,
		Message:    msg,
		Usage:      Usage{PromptTokens: a.PromptEvalCount, CompletionTokens: a.EvalCount, TotalTokens: a.PromptEvalCount + a.EvalCount},
		DoneReason: a.DoneReason,
	}
}

// parseOllamaAnswer decodes a complete answer.
func parseOllamaAnswer(r io.Reader) (Response, error) {
	var a olAnswer
	if err := json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&a); err != nil {
		return Response{}, fmt.Errorf("ollama: %w", err)
	}
	if a.Error != "" {
		return Response{}, fmt.Errorf("ollama: %s", a.Error)
	}
	return a.answer(1), nil
}

// parseOllamaStream reads newline-delimited JSON chunks.
func parseOllamaStream(r io.Reader, onText func(string)) (Response, error) {
	dec := json.NewDecoder(r)
	var out Response
	var text strings.Builder
	var calls []ToolCall
	next := 1
	for {
		var chunk olAnswer
		err := dec.Decode(&chunk)
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, fmt.Errorf("ollama: %w", err)
		}
		if chunk.Error != "" {
			return out, fmt.Errorf("ollama: %s", chunk.Error)
		}
		if chunk.Model != "" {
			out.Model = chunk.Model
		}
		if chunk.Message.Content != "" {
			text.WriteString(chunk.Message.Content)
			onText(chunk.Message.Content)
		}
		for _, tc := range chunk.Message.ToolCalls {
			args := string(tc.Function.Arguments)
			if args == "" {
				args = "{}"
			}
			calls = append(calls, ToolCall{ID: fmt.Sprintf("ollama-%d", next), Name: tc.Function.Name, Arguments: args})
			next++
		}
		if chunk.Done {
			out.DoneReason = chunk.DoneReason
			out.Usage = Usage{PromptTokens: chunk.PromptEvalCount, CompletionTokens: chunk.EvalCount, TotalTokens: chunk.PromptEvalCount + chunk.EvalCount}
		}
	}
	out.Message = Message{Role: RoleAssistant, Parts: []Part{TextPart(text.String())}, ToolCalls: calls}
	return out, nil
}
