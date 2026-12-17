package runcommand

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/feature/featuretest"
	"github.com/charg3d/perekat/internal/protocol"
)

func newModule(t *testing.T) (*Module, *featuretest.Host) {
	t.Helper()
	h := featuretest.NewHost()
	h.Dir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}
	return m, h
}

func TestCommandListUpdatesTheDevice(t *testing.T) {
	m, h := newModule(t)
	h.Devices2.Add(feature.DeviceInfo{ID: "peer", Paired: true})

	list, _ := json.Marshal(map[string]map[string]string{
		"lock": {"name": "Lock", "command": "loginctl lock-session"},
	})
	body, _ := json.Marshal(map[string]string{"commandList": string(list)})
	if err := m.HandlePacket(context.Background(), feature.Packet{
		Type: protocol.TypeRunCommand, DeviceID: "peer", Body: body,
	}); err != nil {
		t.Fatal(err)
	}
	d, _ := h.Devices2.Get("peer")
	if len(d.Commands) != 1 || d.Commands[0].Key != "lock" || d.Commands[0].Name != "Lock" {
		t.Fatalf("commands = %+v", d.Commands)
	}
}

func TestRequestRunsALocalCommand(t *testing.T) {
	m, h := newModule(t)
	if err := os.WriteFile(filepath.Join(h.Dir, "commands.json"),
		[]byte(`{"hello":"echo hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"key": "hello"})
	if err := m.HandlePacket(context.Background(), feature.Packet{
		Type: protocol.TypeRunRequest, DeviceID: "peer", Body: body,
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for len(h.Desktop2.Shelled()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := h.Desktop2.Shelled(); len(got) != 1 || got[0] != "echo hi" {
		t.Fatalf("shelled = %v", got)
	}
}

func TestRequestForTheListAnswers(t *testing.T) {
	m, h := newModule(t)
	if err := os.WriteFile(filepath.Join(h.Dir, "commands.json"),
		[]byte(`{"hello":"echo hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]bool{"requestCommandList": true})
	if err := m.HandlePacket(context.Background(), feature.Packet{
		Type: protocol.TypeRunRequest, DeviceID: "peer", Body: body,
	}); err != nil {
		t.Fatal(err)
	}
	sent := h.Sent()
	if len(sent) != 1 || sent[0].Type != protocol.TypeRunCommand || sent[0].DeviceID != "peer" {
		t.Fatalf("sent = %+v", sent)
	}
	answer, ok := sent[0].Body.(map[string]any)
	if !ok {
		t.Fatalf("body = %#v", sent[0].Body)
	}
	var list map[string]map[string]string
	if err := json.Unmarshal([]byte(answer["commandList"].(string)), &list); err != nil {
		t.Fatal(err)
	}
	if list["hello"]["command"] != "echo hi" {
		t.Fatalf("command list = %#v", list)
	}
}

func TestUnknownCommandDoesNothing(t *testing.T) {
	m, h := newModule(t)
	body, _ := json.Marshal(map[string]string{"key": "missing"})
	if err := m.HandlePacket(context.Background(), feature.Packet{
		Type: protocol.TypeRunRequest, DeviceID: "peer", Body: body,
	}); err != nil {
		t.Fatal(err)
	}
	if got := h.Desktop2.Shelled(); len(got) != 0 {
		t.Fatalf("shelled = %v", got)
	}
}

func TestClipCommands(t *testing.T) {
	list := map[string]entry{}
	for i := 0; i < listMaxEntries+10; i++ {
		list[fmt.Sprintf("key-%d", i)] = entry{Name: "name", Command: "command"}
	}
	big := strings.Repeat("x", 1<<20)
	list["huge"] = entry{Name: big, Command: big}

	got := clipCommands(list)
	if len(got) > listMaxEntries {
		t.Fatalf("kept %d entries, want at most %d", len(got), listMaxEntries)
	}
	for _, e := range got {
		if len(e.Name) > nameMax || len(e.Command) > lineMax {
			t.Fatalf("entry was not clipped: %d %d", len(e.Name), len(e.Command))
		}
	}
}
