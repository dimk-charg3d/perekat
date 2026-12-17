// Package runcommand handles the command list a device publishes and the
// request to run one of its entries.
package runcommand

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"unicode/utf8"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/protocol"
)

// Bounds on what one device may publish, so a paired peer cannot fill memory.
const (
	listMaxEntries = 256
	keyMax         = 128
	nameMax        = 256
	lineMax        = 4096
)

// entry is one command a device offers.
type entry struct {
	Name    string
	Command string
}

// Module is the run-command feature.
type Module struct{ host feature.Host }

// New returns the module.
func New() *Module { return &Module{} }

func (m *Module) Name() string             { return "runcommand" }
func (m *Module) Version() feature.Version { return feature.Version{Major: 1} }

func (m *Module) Init(h feature.Host) error {
	if h == nil {
		return errors.New("runcommand: no host")
	}
	m.host = h
	return nil
}

func (m *Module) Start(context.Context) error { return nil }
func (m *Module) Stop(context.Context) error  { return nil }

func (m *Module) PacketTypes() []string {
	return []string{protocol.TypeRunRequest, protocol.TypeRunCommand}
}

// HandlePacket serves a peer that asks for the command list or runs an entry,
// and keeps the list a peer published.
func (m *Module) HandlePacket(_ context.Context, p feature.Packet) error {
	switch p.Type {
	case protocol.TypeRunRequest:
		m.handleRequest(p)
	case protocol.TypeRunCommand:
		m.handleList(p)
	}
	return nil
}

func (m *Module) commandsPath() string {
	return filepath.Join(m.host.DataDir(), "commands.json")
}

// localCommands reads the command file on every use, so edits apply at once.
func (m *Module) localCommands() map[string]string {
	data, err := os.ReadFile(m.commandsPath())
	if err != nil {
		return nil
	}
	var commands map[string]string
	if err := json.Unmarshal(data, &commands); err != nil {
		m.host.Log().Warn("cannot read commands", "file", m.commandsPath(), "err", err)
		return nil
	}
	return commands
}

func (m *Module) sendCommandList(p feature.Packet) {
	list := map[string]map[string]string{}
	for name, command := range m.localCommands() {
		list[name] = map[string]string{"name": name, "command": command}
	}
	// The protocol carries the list as a JSON document inside a string.
	encoded, _ := json.Marshal(list)
	_ = m.host.Send(p.DeviceID, protocol.TypeRunCommand, map[string]any{"commandList": string(encoded), "canAddCommand": false})
}

func (m *Module) handleRequest(p feature.Packet) {
	var body struct {
		RequestCommandList bool   `json:"requestCommandList"`
		Key                string `json:"key"`
	}
	if err := json.Unmarshal(p.Body, &body); err != nil {
		return
	}
	if body.RequestCommandList {
		m.sendCommandList(p)
	}
	if body.Key == "" {
		return
	}
	command, ok := m.localCommands()[body.Key]
	if !ok {
		m.host.Log().Warn("asked to run an unknown command", "device", p.Peer.Name, "command", body.Key)
		return
	}
	m.host.Log().Info("running command", "device", p.Peer.Name, "command", body.Key)
	cmd := m.host.Desktop().Shell(command)
	if err := cmd.Start(); err != nil {
		m.host.Log().Warn("command failed to start", "command", body.Key, "err", err)
		return
	}
	go cmd.Wait()
}

func (m *Module) handleList(p feature.Packet) {
	var body struct {
		CommandList string `json:"commandList"`
	}
	if err := json.Unmarshal(p.Body, &body); err != nil || body.CommandList == "" {
		return
	}
	var list map[string]entry
	if err := json.Unmarshal([]byte(body.CommandList), &list); err != nil {
		return
	}
	list = clipCommands(list)
	commands := make([]feature.Command, 0, len(list))
	for key, e := range list {
		commands = append(commands, feature.Command{Key: key, Name: e.Name, Command: e.Command})
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].Name < commands[j].Name })
	m.host.Devices().Update(p.DeviceID, func(d *feature.DeviceInfo) {
		d.Commands = commands
	})
}

// clipText cuts s to at most max bytes without splitting a character.
func clipText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// clipCommands bounds a command list a device sent.
func clipCommands(list map[string]entry) map[string]entry {
	out := make(map[string]entry, min(len(list), listMaxEntries))
	for key, e := range list {
		if len(out) == listMaxEntries {
			break
		}
		out[clipText(key, keyMax)] = entry{
			Name:    clipText(e.Name, nameMax),
			Command: clipText(e.Command, lineMax),
		}
	}
	return out
}
