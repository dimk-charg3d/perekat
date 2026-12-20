package adb

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// maxTrackFrame bounds one `adb track-devices` payload: the device list is
// small, and a broken adb must not make the daemon allocate by its word.
const maxTrackFrame = 1 << 20

// DeviceEvent is one snapshot from TrackDevices, or why the stream ended.
type DeviceEvent struct {
	Devices []Device `json:"devices,omitempty"`
	Err     error    `json:"-"`
}

// TrackDevices follows `adb track-devices`, which prints a four-digit hex
// length and then that many bytes of "serial\tstate\n" lines whenever the set
// of devices changes. It is the event-driven alternative to polling List.
// The channel closes when ctx ends or adb exits; the last event may carry the
// error.
func (c *Client) TrackDevices(ctx context.Context) (<-chan DeviceEvent, error) {
	path := c.Path
	if path == "" {
		var err error
		if path, err = Locate(); err != nil {
			return nil, err
		}
	}
	cmd := exec.CommandContext(ctx, path, "track-devices")
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out := make(chan DeviceEvent, 8)
	go func() {
		defer close(out)
		readErr := readTrack(bufio.NewReader(stdout), out, ctx)
		// The process is killed by the context; Wait reaps it.
		waitErr := cmd.Wait()
		if readErr == nil && waitErr != nil && ctx.Err() == nil {
			readErr = fmt.Errorf("adb track-devices: %w", waitErr)
		}
		if readErr != nil && ctx.Err() == nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				readErr = fmt.Errorf("%w: %s", readErr, msg)
			}
			select {
			case out <- DeviceEvent{Err: readErr}:
			case <-ctx.Done():
			}
		}
	}()
	return out, nil
}

// readTrack reads length-prefixed frames until the stream ends.
func readTrack(r *bufio.Reader, out chan<- DeviceEvent, ctx context.Context) error {
	for {
		var header [4]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("adb track-devices: %w", err)
		}
		size, err := strconv.ParseUint(string(header[:]), 16, 32)
		if err != nil {
			return fmt.Errorf("adb track-devices: bad frame length %q", header[:])
		}
		if size > maxTrackFrame {
			return fmt.Errorf("adb track-devices: a frame of %d bytes is too large", size)
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(r, payload); err != nil {
			return fmt.Errorf("adb track-devices: %w", err)
		}
		event := DeviceEvent{Devices: ParseTrackPayload(payload)}
		select {
		case out <- event:
		case <-ctx.Done():
			return nil
		}
	}
}

// ParseTrackPayload reads the "serial\tstate" lines of one track-devices
// frame. It is exported so a caller can read a saved stream.
func ParseTrackPayload(payload []byte) []Device {
	var devices []Device
	for _, line := range strings.Split(string(payload), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		devices = append(devices, Device{
			Serial: fields[0],
			State:  fields[1],
			USB:    !strings.Contains(fields[0], ":"),
		})
	}
	return devices
}

// EncodeTrackFrame is the inverse of ParseTrackPayload, for tests and for a
// tool that replays a recorded stream.
func EncodeTrackFrame(devices []Device) []byte {
	var body strings.Builder
	for _, d := range devices {
		fmt.Fprintf(&body, "%s\t%s\n", d.Serial, d.State)
	}
	frame := make([]byte, 4, 4+body.Len())
	copy(frame, fmt.Sprintf("%04x", body.Len()))
	return append(frame, body.String()...)
}
