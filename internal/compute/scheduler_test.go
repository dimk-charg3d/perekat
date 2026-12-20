package compute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

func TestTelemetryFitsAndScore(t *testing.T) {
	idle := Telemetry{Load1: 0.5, CPUCount: 4, MemTotal: 100, MemFree: 60, GPU: true, Ollama: true, RTT: 10 * time.Millisecond}
	req := Requirements{CPU: 2, Mem: 50, GPU: true, Ollama: true, MaxRTT: time.Second}
	if !idle.Fits(req) {
		t.Fatal("an idle node with the capabilities did not fit")
	}
	if idle.Fits(Requirements{Mem: 70}) {
		t.Fatal("a node with 60 free bytes fit a 70 byte job")
	}
	if idle.Fits(Requirements{CPU: 4}) {
		t.Fatal("a node with 3.5 free cores fit a 4 core job")
	}
	if idle.Fits(Requirements{GPU: false, Ollama: false, MaxRTT: time.Millisecond}) {
		t.Fatal("a node with 10ms RTT fit a 1ms requirement")
	}
	if !idle.Fits(Requirements{GPU: true}) {
		t.Fatal("a GPU requirement rejected a GPU node")
	}

	busy := idle
	busy.Load1 = 4
	if idle.Score(req) <= busy.Score(req) {
		t.Fatalf("idle score %g is not above busy score %g", idle.Score(req), busy.Score(req))
	}
	if !isNegativeInf(idle.Score(Requirements{GPU: false, Ollama: false, Mem: 1000})) {
		t.Fatal("a node that does not fit scored")
	}
}

func isNegativeInf(v float64) bool { return v < -1e308 }

func TestRegistryPickByLoad(t *testing.T) {
	r := NewRegistry()
	r.Update(Node{ID: "busy", Telemetry: Telemetry{Load1: 8, CPUCount: 4, MemTotal: 100, MemFree: 20}})
	r.Update(Node{ID: "idle", Telemetry: Telemetry{Load1: 0.2, CPUCount: 4, MemTotal: 100, MemFree: 80}})
	n, ok := r.Pick(Requirements{})
	if !ok || n.ID != "idle" {
		t.Fatalf("pick = %+v %v, want idle", n, ok)
	}
	// A requirement the idle node cannot meet falls back to the other one.
	r.Update(Node{ID: "gpu", Telemetry: Telemetry{Load1: 6, CPUCount: 4, MemTotal: 100, MemFree: 10, GPU: true}})
	if n, ok := r.Pick(Requirements{GPU: true}); !ok || n.ID != "gpu" {
		t.Fatalf("gpu pick = %+v %v", n, ok)
	}
	if _, ok := r.Pick(Requirements{Ollama: true}); ok {
		t.Fatal("picked a node without Ollama")
	}
}

func TestRegistryPickByRTT(t *testing.T) {
	r := NewRegistry()
	base := Telemetry{Load1: 1, CPUCount: 2, MemTotal: 100, MemFree: 50}
	near := base
	near.RTT = 5 * time.Millisecond
	far := base
	far.RTT = 200 * time.Millisecond
	r.Update(Node{ID: "far", Telemetry: far})
	r.Update(Node{ID: "near", Telemetry: near})
	if n, ok := r.Pick(Requirements{}); !ok || n.ID != "near" {
		t.Fatalf("pick = %+v %v, want near", n, ok)
	}
	r.Remove("near")
	if _, ok := r.Pick(Requirements{MaxRTT: 50 * time.Millisecond}); ok {
		t.Fatal("a 200ms node passed a 50ms limit")
	}
}

func TestRegistryPickByBusy(t *testing.T) {
	r := NewRegistry()
	tel := Telemetry{Load1: 1, CPUCount: 2, MemTotal: 100, MemFree: 50}
	r.Update(Node{ID: "busy", Telemetry: tel, Busy: 8})
	r.Update(Node{ID: "free", Telemetry: tel})
	if n, ok := r.Pick(Requirements{}); !ok || n.ID != "free" {
		t.Fatalf("pick = %+v %v, want free", n, ok)
	}
}

func TestRegistryDeterministicTie(t *testing.T) {
	r := NewRegistry()
	tel := Telemetry{Load1: 1, CPUCount: 2, MemTotal: 100, MemFree: 50}
	r.Update(Node{ID: "b", Telemetry: tel})
	r.Update(Node{ID: "a", Telemetry: tel})
	for i := 0; i < 20; i++ {
		if n, ok := r.Pick(Requirements{}); !ok || n.ID != "a" {
			t.Fatalf("tie pick = %+v %v, want a", n, ok)
		}
	}
}

func TestRegistryConcurrent(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("n%d", i%4)
			for j := 0; j < 50; j++ {
				r.Update(Node{ID: id, Telemetry: Telemetry{Load1: float64(j % 5), CPUCount: 2}})
				r.Pick(Requirements{})
				r.List()
				if j%10 == 0 {
					r.Remove(id)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestSchedulerPriorityAndFIFO(t *testing.T) {
	s := NewScheduler(SchedulerConfig{MaxConcurrent: 1})
	for _, it := range []*QueueItem{
		{ID: "a", Priority: 0},
		{ID: "b", Priority: 5},
		{ID: "c", Priority: 5},
	} {
		if err := s.Enqueue(it); err != nil {
			t.Fatal(err)
		}
	}
	if p := s.Position("b"); p != 1 {
		t.Fatalf("position of b = %d, want 1", p)
	}
	if p := s.Position("c"); p != 2 {
		t.Fatalf("position of c = %d, want 2", p)
	}
	if p := s.Position("a"); p != 3 {
		t.Fatalf("position of a = %d, want 3", p)
	}
	first, ok := s.Next()
	if !ok || first.ID != "b" {
		t.Fatalf("first = %+v %v, want b", first, ok)
	}
	if _, ok := s.Next(); ok {
		t.Fatal("a second job started past MaxConcurrent")
	}
	s.Done("b")
	second, ok := s.Next()
	if !ok || second.ID != "c" {
		t.Fatalf("second = %+v %v, want c", second, ok)
	}
	s.Done("c")
	third, ok := s.Next()
	if !ok || third.ID != "a" {
		t.Fatalf("third = %+v %v, want a", third, ok)
	}
	if p := s.Position("a"); p != 0 {
		t.Fatalf("a running job has position %d", p)
	}
}

func TestSchedulerConcurrencyLimit(t *testing.T) {
	s := NewScheduler(SchedulerConfig{MaxConcurrent: 2})
	for _, id := range []string{"a", "b", "c"} {
		if err := s.Enqueue(&QueueItem{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, ok := s.Next(); !ok {
			t.Fatalf("job %d did not start", i)
		}
	}
	if _, ok := s.Next(); ok {
		t.Fatal("a third job started past MaxConcurrent")
	}
	s.Done("a")
	if _, ok := s.Next(); !ok {
		t.Fatal("no job started after a slot freed")
	}
}

func TestSchedulerQueueFullAndTooLarge(t *testing.T) {
	s := NewScheduler(SchedulerConfig{MaxQueue: 1, CPU: 2, Mem: 100})
	if err := s.Enqueue(&QueueItem{ID: "cpu", Limits: Limits{CPU: 3}}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("cpu = %v, want ErrTooLarge", err)
	}
	if err := s.Enqueue(&QueueItem{ID: "mem", Limits: Limits{Mem: 101}}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("mem = %v, want ErrTooLarge", err)
	}
	if err := s.Enqueue(&QueueItem{ID: "a", Limits: Limits{CPU: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Enqueue(&QueueItem{ID: "b"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("second = %v, want ErrQueueFull", err)
	}
	if err := s.Enqueue(&QueueItem{ID: "a"}); err == nil {
		t.Fatal("a duplicate id was queued")
	}
}

func TestSchedulerResourceLimits(t *testing.T) {
	s := NewScheduler(SchedulerConfig{CPU: 2, Mem: 100})
	for _, it := range []*QueueItem{
		{ID: "a", Limits: Limits{CPU: 1.5, Mem: 60}},
		{ID: "b", Limits: Limits{CPU: 1.5, Mem: 60}},
		{ID: "c", Limits: Limits{CPU: 0.5, Mem: 40}},
	} {
		if err := s.Enqueue(it); err != nil {
			t.Fatal(err)
		}
	}
	if it, ok := s.Next(); !ok || it.ID != "a" {
		t.Fatalf("first = %+v %v", it, ok)
	}
	// b needs 3 cores together with a; c fits exactly.
	if it, ok := s.Next(); !ok || it.ID != "c" {
		t.Fatalf("second = %+v %v, want c", it, ok)
	}
	if _, ok := s.Next(); ok {
		t.Fatal("b started over the CPU budget")
	}
	s.Done("a")
	if it, ok := s.Next(); !ok || it.ID != "b" {
		t.Fatalf("after done = %+v %v, want b", it, ok)
	}
	if stats := s.Stats(); stats.UsedCPU != 2 || stats.UsedMem != 100 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestSchedulerPerRecipeLimit(t *testing.T) {
	s := NewScheduler(SchedulerConfig{Recipes: map[string]int{"x": 1}})
	for _, it := range []*QueueItem{
		{ID: "x1", Recipe: "x"},
		{ID: "x2", Recipe: "x"},
		{ID: "y1", Recipe: "y"},
	} {
		if err := s.Enqueue(it); err != nil {
			t.Fatal(err)
		}
	}
	if it, ok := s.Next(); !ok || it.ID != "x1" {
		t.Fatalf("first = %+v %v", it, ok)
	}
	// x2 is blocked by the per-recipe cap, y1 is not.
	if it, ok := s.Next(); !ok || it.ID != "y1" {
		t.Fatalf("second = %+v %v, want y1", it, ok)
	}
	s.Done("x1")
	if it, ok := s.Next(); !ok || it.ID != "x2" {
		t.Fatalf("third = %+v %v, want x2", it, ok)
	}
}

func TestSchedulerRemoveQueued(t *testing.T) {
	s := NewScheduler(SchedulerConfig{})
	s.Enqueue(&QueueItem{ID: "a"})
	s.Enqueue(&QueueItem{ID: "b"})
	if !s.Remove("a") {
		t.Fatal("a was not removed")
	}
	if s.Position("a") != 0 || s.Position("b") != 1 {
		t.Fatalf("positions after remove: a=%d b=%d", s.Position("a"), s.Position("b"))
	}
	if s.Remove("a") {
		t.Fatal("a was removed twice")
	}
	if stats := s.Stats(); stats.Queued != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestSchedulerConcurrent(t *testing.T) {
	s := NewScheduler(SchedulerConfig{MaxConcurrent: 3, CPU: 4, Mem: 1000})
	const total = 100
	var wg sync.WaitGroup
	var mu sync.Mutex
	started := map[string]bool{}
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("t%d", i)
			for {
				err := s.Enqueue(&QueueItem{ID: id, Recipe: "r", Priority: i % 5, Limits: Limits{CPU: 0.5, Mem: 10}})
				if err == nil {
					return
				}
				// The queue is full or the job is already in: wait and retry.
				time.Sleep(time.Millisecond)
			}
		}(i)
	}
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			it, ok := s.Next()
			if !ok {
				time.Sleep(time.Millisecond)
				continue
			}
			mu.Lock()
			started[it.ID] = true
			mu.Unlock()
			s.Stats()
			s.Position(it.ID)
			s.Done(it.ID)
		}
	}()
	wg.Wait()
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		n := len(started)
		mu.Unlock()
		if n == total {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d jobs ran", n, total)
		}
		time.Sleep(time.Millisecond)
	}
	close(stop)
}

func TestParseMeminfo(t *testing.T) {
	total, free := parseMeminfo([]byte("MemTotal: 1024 kB\nMemFree: 100 kB\nMemAvailable: 400 kB\n"))
	if total != 1024*1024 || free != 400*1024 {
		t.Fatalf("total=%d free=%d", total, free)
	}
	total, free = parseMeminfo([]byte("MemTotal: 2048 kB\nMemFree: 512 kB\n"))
	if total != 2048*1024 || free != 512*1024 {
		t.Fatalf("fallback total=%d free=%d", total, free)
	}
}

func TestLocalProber(t *testing.T) {
	now := time.Unix(1000, 0)
	p := &LocalProber{OllamaAddr: "127.0.0.1:1", Timeout: 50 * time.Millisecond, Now: func() time.Time { return now }}
	tel, err := p.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tel.CPUCount <= 0 || !tel.At.Equal(now) {
		t.Fatalf("telemetry = %+v", tel)
	}
	if tel.Ollama {
		t.Fatal("a dead Ollama port was reported as up")
	}
}

func TestMeasureRTT(t *testing.T) {
	dial := func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
	d, err := MeasureRTT(context.Background(), dial, "peer:1234")
	if err != nil {
		t.Fatal(err)
	}
	if d < 0 {
		t.Fatalf("rtt = %s", d)
	}
	if _, err := MeasureRTT(context.Background(), nil, ""); err == nil {
		t.Fatal("an empty address was measured")
	}
}
