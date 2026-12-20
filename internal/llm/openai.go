package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// OpenAI talks to an OpenAI-compatible server: llama.cpp, LM Studio, vLLM or
// Ollama's /v1 layer.
type OpenAI struct {
	base string
	http *http.Client
}

// NewOpenAI builds a client. baseURL is the server root, for example
// http://127.0.0.1:8080; a trailing /v1 is accepted and normalized away.
func NewOpenAI(baseURL string, opts Options) (*OpenAI, error) {
	base, err := ValidateBaseURL(baseURL, opts.AllowLAN)
	if err != nil {
		return nil, err
	}
	base = strings.TrimSuffix(base, "/v1")
	return &OpenAI{base: base, http: opts.client()}, nil
}

// Kind implements Provider.
func (o *OpenAI) Kind() Kind { return KindOpenAI }

// BaseURL implements Provider.
func (o *OpenAI) BaseURL() string { return o.base }

// Models lists the models the server has.
func (o *OpenAI) Models(ctx context.Context) ([]string, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := o.get(ctx, "/v1/models", &out); err != nil {
		return nil, err
	}
	models := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	return models, nil
}

// Chat implements Provider.
func (o *OpenAI) Chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	stream := onText != nil
	body, err := json.Marshal(toOARequest(req, stream))
	if err != nil {
		return Response{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	resp, err := o.http.Do(httpReq)
	if err != nil {
		return Response{}, fmt.Errorf("openai: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Response{}, statusError("openai", resp)
	}
	if stream {
		return parseOASSE(ctx, resp.Body, onText)
	}
	return parseOAResponse(resp.Body)
}

// get reads one JSON document from a GET path.
func (o *OpenAI) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+path, nil)
	if err != nil {
		return err
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return fmt.Errorf("openai: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return statusError("openai", resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("openai: %w", err)
	}
	return nil
}

// statusError turns a failed answer into an error with a bounded excerpt.
func statusError(provider string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return &StatusError{Provider: provider, Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
}

// --- wire types -------------------------------------------------------------

type oaRequest struct {
	Model       string      `json:"model"`
	Messages    []oaMessage `json:"messages"`
	Tools       []oaTool    `json:"tools,omitempty"`
	Stream      bool        `json:"stream,omitempty"`
	Temperature *float64    `json:"temperature,omitempty"`
	MaxTokens   int         `json:"max_tokens,omitempty"`
}

type oaMessage struct {
	Role       string       `json:"role"`
	Content    any          `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
}

type oaContentPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *oaImageURL `json:"image_url,omitempty"`
}

type oaImageURL struct {
	URL string `json:"url"`
}

type oaToolCall struct {
	Index    *int       `json:"index,omitempty"`
	ID       string     `json:"id,omitempty"`
	Type     string     `json:"type,omitempty"`
	Function oaFunction `json:"function"`
}

type oaFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

type oaTool struct {
	Type     string    `json:"type"`
	Function oaToolDef `json:"function"`
}

type oaToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

// toOARequest converts a request to the OpenAI wire format.
func toOARequest(req Request, stream bool) oaRequest {
	out := oaRequest{Model: req.Model, Stream: stream, Temperature: req.Temperature, MaxTokens: req.MaxTokens}
	for _, m := range req.Messages {
		om := oaMessage{Role: string(m.Role), ToolCallID: m.ToolCallID}
		if m.Role == RoleTool {
			om.Content = m.Text()
		} else {
			om.Content = oaContent(m)
		}
		for _, call := range m.ToolCalls {
			args := call.Arguments
			if args == "" {
				args = "{}"
			}
			om.ToolCalls = append(om.ToolCalls, oaToolCall{
				ID: call.ID, Type: "function",
				Function: oaFunction{Name: call.Name, Arguments: args},
			})
		}
		// A strict OpenAI server wants no empty string beside tool calls.
		if len(om.ToolCalls) > 0 && m.Text() == "" {
			om.Content = nil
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

// oaContent renders a message body: a plain string when it is only text, an
// array of parts when it carries images.
func oaContent(m Message) any {
	if len(m.Images()) == 0 {
		return m.Text()
	}
	var parts []oaContentPart
	for _, p := range m.Parts {
		if p.Image != nil {
			parts = append(parts, oaContentPart{Type: "image_url", ImageURL: &oaImageURL{URL: dataURI(*p.Image)}})
			continue
		}
		parts = append(parts, oaContentPart{Type: "text", Text: p.Text})
	}
	return parts
}

// oaAnswer is a non-streamed answer.
type oaAnswer struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   *string      `json:"content"`
			ToolCalls []oaToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// parseOAResponse decodes a complete answer.
func parseOAResponse(r io.Reader) (Response, error) {
	var a oaAnswer
	if err := json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&a); err != nil {
		return Response{}, fmt.Errorf("openai: %w", err)
	}
	if a.Error != nil {
		return Response{}, fmt.Errorf("openai: %s", a.Error.Message)
	}
	if len(a.Choices) == 0 {
		return Response{}, fmt.Errorf("openai: the answer has no choices")
	}
	choice := a.Choices[0]
	msg := Message{Role: RoleAssistant}
	if choice.Message.Content != nil {
		msg.Parts = []Part{TextPart(*choice.Message.Content)}
	}
	for _, tc := range choice.Message.ToolCalls {
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	return Response{
		Model:      a.Model,
		Message:    msg,
		Usage:      Usage{PromptTokens: a.Usage.PromptTokens, CompletionTokens: a.Usage.CompletionTokens, TotalTokens: a.Usage.TotalTokens},
		DoneReason: choice.FinishReason,
	}, nil
}

// oaChunk is one SSE event.
type oaChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content   *string      `json:"content"`
			ToolCalls []oaToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// parseOASSE reads a server-sent event stream, calling onText for each text
// delta and assembling the final answer, tool calls included. A context that
// ends mid-event reports its cause, not the truncated event.
func parseOASSE(ctx context.Context, r io.Reader, onText func(string)) (Response, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	var out Response
	var text strings.Builder
	calls := map[int]*ToolCall{}
	var order []int
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk oaChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			// A canceled request cuts the body mid-event, so the last line
			// is partial JSON. The context cause is the real reason.
			if cerr := ctx.Err(); cerr != nil {
				return out, fmt.Errorf("openai: %w", cerr)
			}
			return out, fmt.Errorf("openai: bad stream event: %w", err)
		}
		if chunk.Error != nil {
			return out, fmt.Errorf("openai: %s", chunk.Error.Message)
		}
		if chunk.Model != "" {
			out.Model = chunk.Model
		}
		if chunk.Usage != nil {
			out.Usage = Usage{PromptTokens: chunk.Usage.PromptTokens, CompletionTokens: chunk.Usage.CompletionTokens, TotalTokens: chunk.Usage.TotalTokens}
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != nil {
				text.WriteString(*choice.Delta.Content)
				onText(*choice.Delta.Content)
			}
			for _, tc := range choice.Delta.ToolCalls {
				idx := 0
				if tc.Index != nil {
					idx = *tc.Index
				}
				cur := calls[idx]
				if cur == nil {
					cur = &ToolCall{}
					calls[idx] = cur
					order = append(order, idx)
				}
				if tc.ID != "" {
					cur.ID = tc.ID
				}
				if tc.Function.Name != "" {
					cur.Name = tc.Function.Name
				}
				cur.Arguments += tc.Function.Arguments
			}
			if choice.FinishReason != "" {
				out.DoneReason = choice.FinishReason
			}
		}
	}
	if err := sc.Err(); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return out, fmt.Errorf("openai: %w", cerr)
		}
		return out, fmt.Errorf("openai: %w", err)
	}
	out.Message = Message{Role: RoleAssistant, Parts: []Part{TextPart(text.String())}}
	for _, idx := range order {
		out.Message.ToolCalls = append(out.Message.ToolCalls, *calls[idx])
	}
	return out, nil
}
