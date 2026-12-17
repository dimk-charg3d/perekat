package llm

import (
	"strings"
	"testing"
)

func TestMessageHelpers(t *testing.T) {
	msg := UserMessage("hello", Image{MIME: "image/png", Data: []byte("x")}, Image{MIME: "image/jpeg", Data: []byte("y")})
	if msg.Role != RoleUser || msg.Text() != "hello" {
		t.Errorf("message = %+v", msg)
	}
	images := msg.Images()
	if len(images) != 2 || images[1].MIME != "image/jpeg" {
		t.Errorf("images = %+v", images)
	}
	tool := ToolMessage(ToolCall{ID: "c1", Name: "t"}, "answer")
	if tool.Role != RoleTool || tool.ToolCallID != "c1" || tool.ToolName != "t" || tool.Text() != "answer" {
		t.Errorf("tool message = %+v", tool)
	}
}

func TestDataURI(t *testing.T) {
	uri := dataURI(Image{MIME: "image/png", Data: []byte("abc")})
	if uri != "data:image/png;base64,YWJj" {
		t.Errorf("uri = %q", uri)
	}
	// A missing MIME type is detected from the bytes.
	if !strings.HasPrefix(dataURI(Image{Data: []byte("\x89PNG\r\n\x1a\n")}), "data:image/png;base64,") {
		t.Error("the PNG signature was not detected")
	}
}
