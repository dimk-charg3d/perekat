package mcp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func readReq(uri string) *sdk.ReadResourceRequest {
	return &sdk.ReadResourceRequest{Params: &sdk.ReadResourceParams{URI: uri}}
}

func TestResourceDevices(t *testing.T) {
	f := &fakeDaemon{devices: []Device{{ID: "a", Name: "laptop"}}}
	res, err := New(f).resourceDevices(context.Background(), readReq("perekat://devices"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, "laptop") {
		t.Fatalf("res = %+v", res)
	}
}

func TestResourceFile(t *testing.T) {
	f := &fakeDaemon{chunk: Chunk{Data: []byte("hello")}}
	res, err := New(f).resourceFile(context.Background(), readReq("perekat://device/dev1/fs/home/u/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Contents[0].Text != "hello" {
		t.Fatalf("text = %q", res.Contents[0].Text)
	}

	f.chunk = Chunk{Data: []byte{0, 1}}
	res, err = New(f).resourceFile(context.Background(), readReq("perekat://device/dev1/fs/home/u/a.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Contents[0].Text, "binary") {
		t.Fatalf("text = %q", res.Contents[0].Text)
	}

	if _, err := New(f).resourceFile(context.Background(), readReq("perekat://device/dev1/clipboard")); err == nil {
		t.Fatal("a clipboard URI was accepted as a file")
	}
}

func TestResourceClipboard(t *testing.T) {
	f := &fakeDaemon{clips: []Clip{{Text: "copied"}}}
	res, err := New(f).resourceClipboard(context.Background(), readReq("perekat://device/dev1/clipboard"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Contents[0].Text, "copied") {
		t.Fatalf("text = %q", res.Contents[0].Text)
	}
}

func TestResourceClipboardHidesSensitive(t *testing.T) {
	f := &fakeDaemon{clips: []Clip{{Text: "api_key=abc123"}, {Text: "copied"}}}
	res, err := New(f).resourceClipboard(context.Background(), readReq("perekat://device/dev1/clipboard"))
	if err != nil {
		t.Fatal(err)
	}
	text := res.Contents[0].Text
	if strings.Contains(text, "api_key") || !strings.Contains(text, "copied") {
		t.Fatalf("text = %q", text)
	}
}

func TestResourceTaskLogs(t *testing.T) {
	f := &fakeDaemon{logs: []byte("build ok"), more: true}
	res, err := New(f).resourceTaskLogs(context.Background(), readReq("perekat://tasks/t_1/logs"))
	if err != nil {
		t.Fatal(err)
	}
	text := res.Contents[0].Text
	if !strings.Contains(text, "build ok") || !strings.Contains(text, "more output") {
		t.Fatalf("text = %q", text)
	}
	if _, err := New(f).resourceTaskLogs(context.Background(), readReq("perekat://tasks//logs")); err == nil {
		t.Fatal("an empty task id was accepted")
	}
}

func TestSplitDeviceURI(t *testing.T) {
	device, what, rest, err := splitDeviceURI("perekat://device/d1/fs/a/b/c")
	if err != nil || device != "d1" || what != "fs" || rest != "a/b/c" {
		t.Fatalf("got %q %q %q %v", device, what, rest, err)
	}
	// A client percent-encodes what a URI cannot carry as is.
	device, _, rest, err = splitDeviceURI("perekat://device/My%20Phone/fs//home/u/a%20b.txt")
	if err != nil || device != "My Phone" || rest != "/home/u/a b.txt" {
		t.Fatalf("got %q %q %v, want the decoded device and path", device, rest, err)
	}
	if _, _, _, err := splitDeviceURI("perekat://device/d1"); err == nil {
		t.Fatal("a URI without a resource kind was accepted")
	}
	if _, _, _, err := splitDeviceURI("http://example.com"); err == nil {
		t.Fatal("a foreign URI was accepted")
	}
}

func promptReq(name string, args map[string]string) *sdk.GetPromptRequest {
	return &sdk.GetPromptRequest{Params: &sdk.GetPromptParams{Name: name, Arguments: args}}
}

func TestPrompts(t *testing.T) {
	s := New(&fakeDaemon{})
	res, err := s.promptCollectLogs(context.Background(), promptReq("collect-logs", map[string]string{"device": "laptop"}))
	if err != nil || len(res.Messages) != 1 {
		t.Fatalf("res = %+v, err %v", res, err)
	}
	text := res.Messages[0].Content.(*sdk.TextContent).Text
	if !strings.Contains(text, "laptop") || !strings.Contains(text, "perekat_fs_read") {
		t.Fatalf("text = %q", text)
	}

	res, _ = s.promptTransfer(context.Background(), promptReq("transfer-between-devices", map[string]string{
		"from": "a", "to": "b", "paths": "/x,/y", "dir": "/dest",
	}))
	text = res.Messages[0].Content.(*sdk.TextContent).Text
	if !strings.Contains(text, "/x,/y") || !strings.Contains(text, "/dest") {
		t.Fatalf("text = %q", text)
	}

	res, _ = s.promptBuild(context.Background(), promptReq("run-remote-build", map[string]string{"recipe": "go-test", "args": `{"pkg":"./..."}`}))
	text = res.Messages[0].Content.(*sdk.TextContent).Text
	if !strings.Contains(text, "go-test") || !strings.Contains(text, "perekat_compute_submit") {
		t.Fatalf("text = %q", text)
	}
}
