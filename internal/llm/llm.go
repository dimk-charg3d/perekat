// Package llm talks to local language models over the OpenAI-compatible and
// Ollama APIs, finds the servers running on this machine and runs a bounded
// tool-calling agent loop.
//
// Nothing here reaches the internet by accident: endpoints are loopback-only
// unless a caller explicitly allows LAN hosts, and every request is bounded by
// its context.
package llm

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Kind is the API family of a local model server.
type Kind string

const (
	// KindOpenAI is the /v1/chat/completions API (llama.cpp, LM Studio,
	// vLLM and Ollama's compatibility layer).
	KindOpenAI Kind = "openai"
	// KindOllama is the native /api/chat API of Ollama.
	KindOllama Kind = "ollama"
)

// Role is who wrote a message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Image is a picture handed to a vision model.
type Image struct {
	// MIME is the media type, for example image/png.
	MIME string
	// Data is the raw picture, not base64.
	Data []byte
}

// Part is one piece of a message: text or an image.
type Part struct {
	Text  string
	Image *Image
}

// TextPart makes a text part.
func TextPart(text string) Part { return Part{Text: text} }

// ImagePart makes an image part.
func ImagePart(mime string, data []byte) Part {
	return Part{Image: &Image{MIME: mime, Data: data}}
}

// ToolCall is a model's request to run one tool.
type ToolCall struct {
	ID string
	// Name is the tool name.
	Name string
	// Arguments is the JSON object the tool receives.
	Arguments string
}

// Message is one entry of a conversation.
type Message struct {
	Role  Role
	Parts []Part
	// ToolCalls is set on assistant messages that ask for tools.
	ToolCalls []ToolCall
	// ToolCallID links a tool result to the call it answers.
	ToolCallID string
	// ToolName is the name of the answered call, for APIs that want it.
	ToolName string
}

// Text joins the text parts of a message.
func (m Message) Text() string {
	var b strings.Builder
	for _, p := range m.Parts {
		if p.Image == nil {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// Images returns the image parts of a message.
func (m Message) Images() []Image {
	var out []Image
	for _, p := range m.Parts {
		if p.Image != nil {
			out = append(out, *p.Image)
		}
	}
	return out
}

// SystemMessage starts a conversation with instructions.
func SystemMessage(text string) Message {
	return Message{Role: RoleSystem, Parts: []Part{TextPart(text)}}
}

// UserMessage is a question, optionally with pictures.
func UserMessage(text string, images ...Image) Message {
	parts := []Part{TextPart(text)}
	for _, img := range images {
		parts = append(parts, ImagePart(img.MIME, img.Data))
	}
	return Message{Role: RoleUser, Parts: parts}
}

// ToolMessage is the answer of one tool call.
func ToolMessage(call ToolCall, content string) Message {
	return Message{Role: RoleTool, Parts: []Part{TextPart(content)}, ToolCallID: call.ID, ToolName: call.Name}
}

// Tool describes a function the model may call.
type Tool struct {
	Name        string
	Description string
	// Schema is the JSON schema of the arguments object.
	Schema string
}

// Request is one chat completion.
type Request struct {
	Model    string
	Messages []Message
	Tools    []Tool
	// Temperature is omitted when nil.
	Temperature *float64
	// MaxTokens is omitted when zero.
	MaxTokens int
}

// Usage counts the tokens of a completion.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// Response is one model answer.
type Response struct {
	Model   string
	Message Message
	Usage   Usage
	// DoneReason is why generation stopped, as the server reported it.
	DoneReason string
}

// Provider is one local model server.
type Provider interface {
	Kind() Kind
	BaseURL() string
	// Models lists the models the server has.
	Models(ctx context.Context) ([]string, error)
	// Chat runs one completion. When onText is not nil the answer is streamed
	// and onText receives each text delta; the full answer is returned either
	// way.
	Chat(ctx context.Context, req Request, onText func(string)) (Response, error)
}

// ModelDescriber is implemented by providers that can say what a model
// supports, such as Ollama's "vision" or "tools". An OpenAI-compatible server
// has no such endpoint and simply does not implement it.
type ModelDescriber interface {
	Capabilities(ctx context.Context, model string) ([]string, error)
}

// Options configure a client.
type Options struct {
	// Client replaces the default HTTP client.
	Client *http.Client
	// Timeout bounds one request when Client is nil. Zero means no timeout:
	// the caller's context then decides.
	Timeout time.Duration
	// AllowLAN permits non-loopback endpoints. It must be set only from an
	// explicit configuration.
	AllowLAN bool
}

// client returns the HTTP client to use.
func (o Options) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return &http.Client{Timeout: o.Timeout}
}

// StatusError is a non-2xx answer of a model server.
type StatusError struct {
	Provider string
	Status   int
	// Body is a short excerpt of the answer.
	Body string
}

// Error implements error.
func (e *StatusError) Error() string {
	msg := fmt.Sprintf("%s: HTTP %d", e.Provider, e.Status)
	if e.Body != "" {
		msg += ": " + e.Body
	}
	return msg
}

// ErrNoModelServer means discovery found nothing on this machine.
var ErrNoModelServer = errors.New("no local model server found on 127.0.0.1:11434, 127.0.0.1:8080 or 127.0.0.1:1234")

// ValidateBaseURL checks an endpoint. Only http and https are accepted, and
// the host must be loopback unless allowLAN is set.
func ValidateBaseURL(raw string, allowLAN bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid model server address %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("model server address %q must start with http:// or https://", raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("model server address %q has no host", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("model server address %q must not carry credentials", raw)
	}
	host := u.Hostname()
	if !allowLAN && !isLoopbackHost(host) {
		return "", fmt.Errorf("model server %q is not local; set the endpoint explicitly to allow LAN hosts", host)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// isLoopbackHost reports whether a host names this machine.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// dataURI renders an image for vision APIs.
func dataURI(img Image) string {
	mime := img.MIME
	if mime == "" {
		mime = http.DetectContentType(img.Data)
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
}
