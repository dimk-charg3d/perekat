package phonehost

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
)

// Gesture is a touch or key action for the phone's accessibility service.
// Coordinates are fractions of the display, 0 to 1, so the daemon does not
// need to know the screen size.
type Gesture struct {
	// Kind is tap, swipe, text, back, home, recents or scroll.
	Kind string `json:"kind"`
	// X and Y are where a tap or drag starts.
	X float64 `json:"x,omitempty"`
	Y float64 `json:"y,omitempty"`
	// X2 and Y2 are where a drag ends.
	X2 float64 `json:"x2,omitempty"`
	Y2 float64 `json:"y2,omitempty"`
	// Duration is how long the gesture takes, in milliseconds.
	Duration int `json:"duration,omitempty"`
	// Text is typed into the focused field.
	Text string `json:"text,omitempty"`
}

// frame is a picture or tree the application sends back, or why it could not.
type frame struct {
	data []byte
	err  error
}

var (
	screen frameQueue
	tree   frameQueue

	accessibility atomic.Bool
)

// frameQueue holds at most one answer and lets one request wait for it.
type frameQueue struct {
	lock sync.Mutex
	once sync.Mutex
	ch   chan frame
}

func (q *frameQueue) request(ctx context.Context, ask Event) ([]byte, error) {
	// One capture at a time: the application answers the newest request.
	q.once.Lock()
	defer q.once.Unlock()
	ch := make(chan frame, 1)
	q.lock.Lock()
	q.ch = ch
	q.lock.Unlock()
	Push(ask)
	select {
	case f := <-ch:
		if f.err != nil {
			return nil, f.err
		}
		return f.data, nil
	case <-ctx.Done():
		// Late answers go to the abandoned channel and are dropped.
		q.lock.Lock()
		if q.ch == ch {
			q.ch = nil
		}
		q.lock.Unlock()
		return nil, ctx.Err()
	}
}

func (q *frameQueue) deliver(f frame) {
	q.lock.Lock()
	ch := q.ch
	q.lock.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- f:
	default:
	}
}

// Screen requests one frame of the display and waits for the application to
// send it. The projection is only started for that frame, so nothing is
// captured while nobody asks.
func Screen(ctx context.Context) ([]byte, error) {
	return screen.request(ctx, Event{Type: "screen"})
}

// ScreenFrame records a captured frame, PNG or JPEG.
func ScreenFrame(data []byte) { screen.deliver(frame{data: data}) }

// ScreenFailed reports that the frame could not be captured.
func ScreenFailed(err error) { screen.deliver(frame{err: err}) }

// UITree requests the accessibility tree of the screen in front.
func UITree(ctx context.Context) ([]byte, error) {
	return tree.request(ctx, Event{Type: "ui"})
}

// UITreeJSON records the tree the application dumped.
func UITreeJSON(data []byte) { tree.deliver(frame{data: data}) }

// UITreeFailed reports that the tree could not be read.
func UITreeFailed(err error) { tree.deliver(frame{err: err}) }

// SendGesture queues a gesture for the accessibility service. Gestures are
// dropped when the queue is full: a stale touch is worse than a missing one.
func SendGesture(g Gesture) {
	Push(Event{Type: "gesture", Gesture: &g})
}

// SetAccessibility records whether the accessibility service is connected.
func SetAccessibility(active bool) { accessibility.Store(active) }

// Accessibility reports whether the accessibility service is connected.
func Accessibility() bool { return accessibility.Load() }

// ErrNoAccessibility is returned when the phone cannot replay input because
// the accessibility service is not connected.
var ErrNoAccessibility = errors.New("the accessibility service is not running: turn on Перекат in the phone's accessibility settings")
