package task

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// TestRegistryReportsServicesAndRunning checks the live status the IPC agent
// page reads: the registered services and the tasks currently being handled.
func TestRegistryReportsServicesAndRunning(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	r := mustRegistry(t, "compute.exec", func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error) {
		emit(Update{State: StateRunning, Progress: 0.25, Message: "quarter"})
		close(started)
		<-release
		return json.RawMessage(`null`), nil
	})

	if services := r.Services(); len(services) != 1 || services[0] != "compute.exec" {
		t.Fatalf("services = %v", services)
	}

	s := newFakeStream(Request{ID: "r1", Service: "compute.exec"})
	done := make(chan error, 1)
	go func() { done <- r.Dispatch(context.Background(), s) }()
	<-started

	deadline := time.Now().Add(2 * time.Second)
	for {
		running := r.Running()
		if len(running) == 1 {
			if running[0].ID != "r1" || running[0].Service != "compute.exec" || running[0].Progress != 0.25 || running[0].Message != "quarter" {
				t.Fatalf("running = %+v", running)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("running = %+v, want one task", running)
		}
		time.Sleep(time.Millisecond)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if running := r.Running(); len(running) != 0 {
		t.Fatalf("running after the end = %+v", running)
	}
}
