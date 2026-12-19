package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/llm"
)

func TestModelEndpointsMapsThePagesShape(t *testing.T) {
	got := modelEndpoints([]llm.Endpoint{
		{Kind: llm.KindOllama, BaseURL: "http://127.0.0.1:11434", Models: []string{"llava:latest", "qwen3"}},
		{Kind: llm.KindOpenAI, BaseURL: "http://127.0.0.1:8080"},
	})
	if len(got) != 2 {
		t.Fatalf("got %d endpoints, want 2", len(got))
	}
	if got[0].Kind != "ollama" || got[0].BaseURL != "http://127.0.0.1:11434" || len(got[0].Models) != 2 {
		t.Errorf("first endpoint = %+v", got[0])
	}
	if got[1].Models == nil {
		t.Error("a server with no models must map to an empty list, not nil")
	}
}

func TestModelEndpointJSONUsesTheFieldsThePageReads(t *testing.T) {
	data, err := json.Marshal(modelEndpoints([]llm.Endpoint{{Kind: llm.KindOpenAI, BaseURL: "http://127.0.0.1:1234", Models: []string{}}}))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{`"baseURL":"http://127.0.0.1:1234"`, `"models":[]`, `"kind":"openai"`} {
		if !strings.Contains(text, want) {
			t.Errorf("%s is missing from %s", want, text)
		}
	}
	if strings.Contains(text, `"BaseURL"`) || strings.Contains(text, `"Models"`) {
		t.Errorf("Go field names leaked into the JSON: %s", text)
	}
}

func TestImageDataURINamesTheRealType(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nrest of the picture")
	if got, want := imageDataURI(png), "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png); got != want {
		t.Errorf("png = %q, want %q", got, want)
	}
	jpeg := []byte("\xff\xd8\xff\xe0rest of the picture")
	if got := imageDataURI(jpeg); !strings.HasPrefix(got, "data:image/jpeg;base64,") {
		t.Errorf("jpeg = %q, want an image/jpeg data URI", got)
	}
	if got := imageDataURI([]byte("not a picture")); !strings.HasPrefix(got, "data:image/png;base64,") {
		t.Errorf("unknown data = %q, want the png fallback", got)
	}
}

func TestAskRequestDecodesWhatThePageSends(t *testing.T) {
	var req AskRequest
	if err := json.Unmarshal([]byte(`{"question":"what is on the tablet?","device":"tablet","endpoint":"http://127.0.0.1:11434","model":"llava"}`), &req); err != nil {
		t.Fatal(err)
	}
	if req.Question != "what is on the tablet?" || req.Device != "tablet" || req.Endpoint != "http://127.0.0.1:11434" || req.Model != "llava" {
		t.Errorf("decoded %+v", req)
	}
}

// fakeAsker stands in for the local model: it records what Ask passed and
// streams one piece of text back through the emitter.
type fakeAsker struct {
	question string
	images   []llm.Image
	onText   func(string)
	answer   string
	err      error
}

func (f *fakeAsker) Ask(ctx context.Context, question string, images []llm.Image, onText func(string)) (string, error) {
	f.question = question
	f.images = images
	f.onText = onText
	if onText != nil {
		onText("part")
	}
	return f.answer, f.err
}

func TestAskModelStreamsToThePageEvent(t *testing.T) {
	var names []string
	var data []interface{}
	a := &App{events: func(name string, d ...interface{}) {
		names = append(names, name)
		data = append(data, d...)
	}}
	ai := &fakeAsker{answer: "the whole answer"}
	got, err := a.askModel(context.Background(), ai, "what is on the tablet?")
	if err != nil || got != "the whole answer" {
		t.Fatalf("askModel = %q, %v", got, err)
	}
	if ai.question != "what is on the tablet?" || ai.images != nil {
		t.Errorf("passed question %q and images %v", ai.question, ai.images)
	}
	if ai.onText == nil {
		t.Fatal("Ask got a nil onText: the answer would not stream in the window")
	}
	if len(names) != 1 || names[0] != askDeltaEvent {
		t.Errorf("events = %v, want one %q", names, askDeltaEvent)
	}
	if len(data) != 1 || data[0] != "part" {
		t.Errorf("event data = %v, want [part]", data)
	}
}

func TestAskTextIsQuietWithoutAWindow(t *testing.T) {
	a := &App{}
	a.askText()("")     // an empty delta is not an event
	a.askText()("late") // no window: dropped, not a panic
}
