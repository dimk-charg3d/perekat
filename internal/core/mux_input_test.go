package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
)

// inputPair links two cores where b serves input.v1 with the given policy and
// injector.
func inputPair(t *testing.T, authorize func(context.Context, InputRequest) error, inject func(context.Context, InputRequest) (json.RawMessage, error)) (*Core, *Core) {
	t.Helper()
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	b.SetStreamServices(&StreamServices{Input: func(protocol.Identity) stream.ServiceHandler {
		return InputHandler(authorize, inject)
	}})
	t.Cleanup(func() { b.SetStreamServices(nil) })
	connectCores(t, a, b)
	muxOf(t, a, b.Self().DeviceID)
	return a, b
}

// askInput sends one request and reads the answer.
func askInput(t *testing.T, a *Core, peer string, req InputRequest) (InputResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := a.OpenStream(ctx, peer, inputService)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return RequestInput(ctx, s, req)
}

func TestInputAllow(t *testing.T) {
	var got InputRequest
	a, b := inputPair(t,
		func(_ context.Context, req InputRequest) error {
			got = req
			return nil
		},
		func(_ context.Context, req InputRequest) (json.RawMessage, error) {
			return json.RawMessage(`{"nodes":3}`), nil
		})
	res, err := askInput(t, a, b.Self().DeviceID, InputRequest{Op: InputUITree})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || string(res.Tree) != `{"nodes":3}` {
		t.Fatalf("answer = %+v", res)
	}
	if got.Op != InputUITree {
		t.Fatalf("authorize saw %+v", got)
	}
}

func TestInputCarriesFrameBinding(t *testing.T) {
	var got InputRequest
	a, b := inputPair(t,
		func(context.Context, InputRequest) error { return nil },
		func(_ context.Context, req InputRequest) (json.RawMessage, error) {
			got = req
			return nil, nil
		})
	_, err := askInput(t, a, b.Self().DeviceID, InputRequest{
		Op: InputTap, X: 3, Y: 4, FrameID: "f-abc", Orientation: "landscape",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.FrameID != "f-abc" || got.Orientation != "landscape" {
		t.Fatalf("the frame binding was lost on the wire: %+v", got)
	}
}

func TestInputDeniedByPolicy(t *testing.T) {
	injected := false
	a, b := inputPair(t,
		func(context.Context, InputRequest) error { return errors.New("needs the interactive profile") },
		func(context.Context, InputRequest) (json.RawMessage, error) {
			injected = true
			return nil, nil
		})
	_, err := askInput(t, a, b.Self().DeviceID, InputRequest{Op: InputTap, X: 1, Y: 2})
	if err == nil || err.Error() != "needs the interactive profile" {
		t.Fatalf("err = %v", err)
	}
	if injected {
		t.Fatal("a denied gesture was injected")
	}
}

func TestInputMalformed(t *testing.T) {
	authorized := false
	a, b := inputPair(t,
		func(context.Context, InputRequest) error {
			authorized = true
			return nil
		},
		func(context.Context, InputRequest) (json.RawMessage, error) { return nil, nil })
	for _, req := range []InputRequest{
		{},
		{Op: "fly"},
		{Op: InputTap, X: -1, Y: 0},
		{Op: InputSwipe, X: 0, Y: 0, X2: 1, Y2: 1, DurationMs: 70000},
		{Op: InputKey},
		{Op: InputText},
	} {
		if _, err := askInput(t, a, b.Self().DeviceID, req); err == nil {
			t.Fatalf("request %+v was accepted", req)
		}
	}
	if authorized {
		t.Fatal("a malformed request reached the policy")
	}
}

// Without a policy installed every input stream is refused.
func TestInputWithoutPolicy(t *testing.T) {
	a, b := inputPair(t, nil, nil)
	_, err := askInput(t, a, b.Self().DeviceID, InputRequest{Op: InputTap})
	if err == nil {
		t.Fatal("input without a policy was accepted")
	}
}

// A peer cannot open input.v1 when the daemon serves no input handler.
func TestInputServiceNotInstalled(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)
	muxOf(t, a, b.Self().DeviceID)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := a.OpenStream(ctx, b.Self().DeviceID, inputService)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := bufio.NewReader(s).ReadString('\n'); err == nil {
		t.Fatal("an uninstalled input service was accepted")
	}
}

func TestInputHandlerRejectsOversizedRequest(t *testing.T) {
	s := &bufferStream{}
	s.WriteString(strings.Repeat("x", maxStreamHeader+1))
	authorized := false
	h := InputHandler(
		func(context.Context, InputRequest) error { authorized = true; return nil },
		func(context.Context, InputRequest) (json.RawMessage, error) { return nil, nil },
	)
	if err := h(context.Background(), s); !errors.Is(err, errStreamHeaderTooLarge) {
		t.Fatalf("InputHandler = %v, want errStreamHeaderTooLarge", err)
	}
	if authorized {
		t.Fatal("an oversized request reached the policy")
	}
}

func TestInputOpGesture(t *testing.T) {
	for _, op := range InputOps() {
		want := op != InputUITree
		if op.gesture() != want {
			t.Errorf("%s.gesture() = %v, want %v", op, op.gesture(), want)
		}
	}
}
