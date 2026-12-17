package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
	"github.com/charg3d/perekat/internal/task"
)

// taskService is the stream service that carries task requests.
const taskService = "task.run"

// streamLink feeds the mux the perekat.stream packets forwarded by the link's
// read loop, while leaving ordinary packets to the core.
type streamLink struct {
	l  *link.Link
	in <-chan protocol.Packet
}

func (s streamLink) Send(p protocol.Packet) error { return s.l.Send(p) }

func (s streamLink) Receive() (protocol.Packet, error) {
	select {
	case p, ok := <-s.in:
		if !ok {
			return protocol.Packet{}, io.EOF
		}
		return p, nil
	case <-s.l.Done():
		return protocol.Packet{}, io.EOF
	}
}

func (s streamLink) Done() <-chan struct{} { return s.l.Done() }

// Close does nothing: the link is shared with the core, which closes it.
func (s streamLink) Close() error { return nil }

func (s streamLink) SetWriteDeadline(t time.Time) error { return s.l.SetWriteDeadline(t) }

// startMux creates the multiplexed stream layer for a paired link when both
// sides support it. It returns the mux and the channel the read loop must feed
// with perekat.stream packets, or nils when the old payload path is used.
func (c *Core) startMux(l *link.Link) (*stream.Mux, chan protocol.Packet) {
	id := l.Peer.DeviceID
	paired := c.trust.Matches(id, l.Cert.Raw)

	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.devices[id]
	if d == nil || d.link != l || d.mux != nil || !paired ||
		!speaksPerekat(l.Peer) || !accepts(l.Peer, protocol.TypeStream) || !d.caps.Supports("stream", 1) {
		return nil, nil
	}

	in := make(chan protocol.Packet, 64)
	m, err := stream.New(stream.Config{
		Link:       streamLink{l: l, in: in},
		Peer:       l.Peer,
		Self:       c.links.Self,
		MaxStreams: d.caps.Limits.MaxStreams,
		Window:     d.caps.Limits.StreamWindow,
		FrameData:  stream.MaxFrameData,
		Authorize:  c.authorizeStream,
	})
	if err != nil {
		c.log.Debug("stream layer not started", "device", l.Peer.DeviceName, "err", err)
		return nil, nil
	}
	if err := m.Handle(taskService, func(ctx context.Context, s stream.Stream) error {
		return c.tasks.DispatchObserved(ctx, s, func(u task.Update) {
			c.bus.PublishTopic(event.TopicTaskState, u)
		})
	}); err != nil {
		c.log.Debug("task service not registered", "device", l.Peer.DeviceName, "err", err)
		go m.Close()
		return nil, nil
	}
	if err := c.registerFSStream(l, m); err != nil {
		c.log.Debug("file service not registered", "device", l.Peer.DeviceName, "err", err)
		go m.Close()
		return nil, nil
	}
	d.mux = m
	return m, in
}

// authorizeStream is the default allowlist of stream services. Compute and MCP
// services are added by their modules later; nothing else is reachable.
func (c *Core) authorizeStream(peer protocol.Identity, service string) error {
	switch service {
	case taskService, fsService:
		return nil
	}
	return fmt.Errorf("stream service %q is not allowed", service)
}

// taskHealth is the task service that reports the link health of this device.
// It is the first tenant of the task layer and proves the lifecycle end to end.
func (c *Core) taskHealth(ctx context.Context, req task.Request, emit func(task.Update)) (json.RawMessage, error) {
	emit(task.Update{State: task.StateRunning, Progress: 0.5, Message: "collecting link health"})
	c.mu.Lock()
	out := make([]LinkHealth, 0, len(c.devices))
	for _, d := range c.devices {
		if d.link != nil {
			out = append(out, *health(d))
		}
	}
	c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	emit(task.Update{State: task.StateRunning, Progress: 1, Message: "done"})
	return json.Marshal(out)
}
