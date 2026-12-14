package core

import (
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/event"
)

func waitTopic(t *testing.T, ch <-chan event.Envelope, want event.Topic) event.Envelope {
	t.Helper()
	select {
	case env := <-ch:
		if env.Topic != want {
			t.Fatalf("topic = %q, want %q", env.Topic, want)
		}
		return env
	case <-time.After(2 * time.Second):
		t.Fatalf("no %s event", want)
		return event.Envelope{}
	}
}

func TestSettingsChangedEvent(t *testing.T) {
	c := newTestCore(t)
	ch, cancel := c.Events().SubscribeTopics(event.TopicSettingsChanged)
	defer cancel()

	if err := c.saveStored(); err != nil {
		t.Fatal(err)
	}
	waitTopic(t, ch, event.TopicSettingsChanged)
}

func TestDisconnectedEvents(t *testing.T) {
	c := newTestCore(t)
	l := testLink(t, c, "peer_device_0123456789abcdef0123", "peer", "desktop")
	c.mu.Lock()
	c.devices[l.Peer.DeviceID] = &device{link: l}
	c.mu.Unlock()

	ch, cancel := c.Events().SubscribeTopics(event.TopicDeviceDisconnected, event.TopicLinkClosed)
	defer cancel()

	c.noteDisconnected(l)
	waitTopic(t, ch, event.TopicDeviceDisconnected)
	waitTopic(t, ch, event.TopicLinkClosed)

	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.devices[l.Peer.DeviceID]; d != nil && d.link != nil {
		t.Fatal("the link was not cleared")
	}
}
