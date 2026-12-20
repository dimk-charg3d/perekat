package adb

import (
	"context"
	"testing"
	"time"
)

func TestParseTrackPayload(t *testing.T) {
	devices := ParseTrackPayload([]byte("AAA\tdevice\nBBB\tunauthorized\n10.0.0.2:5555\tdevice\n"))
	if len(devices) != 3 {
		t.Fatalf("devices = %+v", devices)
	}
	if devices[0].Serial != "AAA" || !devices[0].USB || !devices[0].Usable() {
		t.Fatalf("usb device = %+v", devices[0])
	}
	if devices[1].Usable() {
		t.Fatalf("an unauthorized device is usable: %+v", devices[1])
	}
	if devices[2].USB {
		t.Fatalf("a network device is marked USB: %+v", devices[2])
	}
}

func TestEncodeTrackFrameRoundTrip(t *testing.T) {
	want := []Device{{Serial: "AAA", State: "device"}, {Serial: "10.0.0.2:5555", State: "offline"}}
	frame := EncodeTrackFrame(want)
	got := ParseTrackPayload(frame[4:])
	if len(got) != len(want) {
		t.Fatalf("round trip = %+v", got)
	}
	for i := range want {
		if got[i].Serial != want[i].Serial || got[i].State != want[i].State {
			t.Fatalf("round trip = %+v, want %+v", got, want)
		}
	}
}

// trackScript prints two frames and then stays alive like adb does.
const trackScript = `frame() { printf '%04x' "${#1}"; printf '%s' "$1"; }
frame 'AAA	device
'
frame 'AAA	offline
BBB	device
'
sleep 5
`

func TestTrackDevicesStreams(t *testing.T) {
	c := fakeADB(t, trackScript)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := c.TrackDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first := <-events
	if first.Err != nil || len(first.Devices) != 1 || first.Devices[0].State != "device" {
		t.Fatalf("first event = %+v", first)
	}
	second := <-events
	if second.Err != nil || len(second.Devices) != 2 || second.Devices[1].Serial != "BBB" {
		t.Fatalf("second event = %+v", second)
	}
	cancel()
	// The channel must close after cancellation; a leaked goroutine or a
	// blocked send would hang here.
	for range events {
	}
}

func TestTrackDevicesClosesWithoutData(t *testing.T) {
	c := fakeADB(t, "sleep 5\n")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	events, err := c.TrackDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range events {
	}
}

func TestTrackDevicesReportsABadFrame(t *testing.T) {
	c := fakeADB(t, `printf 'zzzz'
`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	events, err := c.TrackDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var last DeviceEvent
	for e := range events {
		last = e
	}
	if last.Err == nil {
		t.Fatal("a malformed frame was accepted")
	}
}
