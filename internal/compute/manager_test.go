package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// catalogFor builds a catalog over a fresh workspace. The workspace is
// returned so tests can gate recipes with files.
func catalogFor(t *testing.T) (*Catalog, string) {
	t.Helper()
	ws := t.TempDir()
	cat := &Catalog{
		workspace: ws,
		recipes: map[string]Recipe{
			"echo": {Argv: []string{"sh", "-c", "printf 'hello'; printf 'oops' >&2"}},
			"flood": {
				Argv:   []string{"sh", "-c", "while true; do printf '0123456789'; done"},
				Limits: Limits{Timeout: "10s", MaxOutputBytes: 500},
			},
			"slow": {Argv: []string{"sh", "-c", "sleep 10"}},
			"artifact": {
				Argv:      []string{"sh", "-c", "printf data > " + filepath.Join(ws, "out.txt")},
				Artifacts: []string{filepath.Join(ws, "out.txt")},
			},
			// gated waits for <path>/start, prints one, waits for
			// <path>/go, then prints two on stderr. It makes streaming
			// tests deterministic: nothing is written before the test
			// subscribed.
			"gated": {
				Argv:   []string{"sh", "-c", "while [ ! -f {path}/start ]; do sleep 0.01; done; printf one; while [ ! -f {path}/go ]; do sleep 0.01; done; printf two >&2"},
				Inputs: map[string]Input{"path": {Kind: InputText}},
			},
			// stamp appends its tag and waits while the gate file exists.
			"stamp": {
				Argv:   []string{"sh", "-c", "printf %s {tag} >> " + filepath.Join(ws, "order") + "; while [ -f " + filepath.Join(ws, "gate") + " ]; do sleep 0.01; done"},
				Inputs: map[string]Input{"tag": {Kind: InputText}},
			},
			// hold appends a mark and waits while the hold file exists.
			"hold": {Argv: []string{"sh", "-c", "printf x >> " + filepath.Join(ws, "starts") + "; while [ -f " + filepath.Join(ws, "hold") + " ]; do sleep 0.01; done"}},
			// count appends a run mark and prints both streams.
			"count": {Argv: []string{"sh", "-c", "printf x >> " + filepath.Join(ws, "runs") + "; printf out; printf err >&2"}},
			// tagged appends its tag and echoes it.
			"tagged": {
				Argv:   []string{"sh", "-c", "printf %s {tag} >> " + filepath.Join(ws, "runs") + "; printf %s {tag}"},
				Inputs: map[string]Input{"tag": {Kind: InputText}},
			},
		},
	}
	return cat, ws
}

// managerFor builds a manager with the default (unlimited) scheduler.
func managerFor(t *testing.T) (*Manager, string) {
	t.Helper()
	m, _, dir := managerWith(t, Config{})
	return m, dir
}

// managerWith builds a manager with a config and returns it with the recipe
// workspace and the log directory.
func managerWith(t *testing.T, cfg Config) (*Manager, string, string) {
	t.Helper()
	cat, ws := catalogFor(t)
	dir := filepath.Join(t.TempDir(), "compute")
	m, err := NewManagerConfig(cat, &Runner{}, dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, ws, dir
}

func waitDone(t *testing.T, m *Manager, id string) Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.Wait(ctx, id); err != nil {
		t.Fatal(err)
	}
	task, ok := m.Status(id)
	if !ok {
		t.Fatal("task disappeared")
	}
	return task
}

func TestManagerRunsAndKeepsLogs(t *testing.T) {
	m, dir := managerFor(t)
	task, err := m.Submit(SubmitRequest{Recipe: "echo"})
	if err != nil {
		t.Fatal(err)
	}
	task = waitDone(t, m, task.ID)
	if task.State != StateDone || task.ExitCode != 0 {
		t.Fatalf("task = %+v", task)
	}
	data, more, err := m.Logs(task.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if more || !strings.Contains(string(data), "hello") || !strings.Contains(string(data), "oops") {
		t.Fatalf("logs = %q more=%v", data, more)
	}
	if info, err := os.Stat(filepath.Join(dir, task.ID+".log")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("log file: %v %v", info, err)
	}
	// Offset reads the tail.
	tail, _, err := m.Logs(task.ID, 2, 1024)
	if err != nil || string(tail) != string(data[2:]) {
		t.Fatalf("tail = %q, err %v", tail, err)
	}
}

func TestManagerOutputLimit(t *testing.T) {
	m, _ := managerFor(t)
	task, err := m.Submit(SubmitRequest{Recipe: "flood"})
	if err != nil {
		t.Fatal(err)
	}
	task = waitDone(t, m, task.ID)
	if task.State != StateFailed || !task.Truncated {
		t.Fatalf("task = %+v", task)
	}
	data, more, err := m.Logs(task.ID, 0, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if more || len(data) > 500 {
		t.Fatalf("log = %d bytes, more=%v", len(data), more)
	}
}

func TestManagerCancel(t *testing.T) {
	m, _ := managerFor(t)
	task, err := m.Submit(SubmitRequest{Recipe: "slow"})
	if err != nil {
		t.Fatal(err)
	}
	// Wait until it is running.
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, _ := m.Status(task.ID)
		if s.State == StateRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task never started: %+v", s)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := m.Cancel(task.ID); err != nil {
		t.Fatal(err)
	}
	task = waitDone(t, m, task.ID)
	if task.State != StateCanceled {
		t.Fatalf("task = %+v", task)
	}
	if err := m.Cancel(task.ID); err == nil {
		t.Fatal("cancelling a finished task succeeded")
	}
}

func TestManagerArtifact(t *testing.T) {
	m, dir := managerFor(t)
	task, err := m.Submit(SubmitRequest{Recipe: "artifact"})
	if err != nil {
		t.Fatal(err)
	}
	task = waitDone(t, m, task.ID)
	if task.State != StateDone {
		t.Fatalf("task = %+v", task)
	}
	if len(task.Artifacts) != 1 || task.Artifacts[0].Name != "out.txt" || task.Artifacts[0].Size != 4 {
		t.Fatalf("artifacts = %+v", task.Artifacts)
	}
	if !strings.HasPrefix(task.Artifacts[0].Path, dir) {
		t.Fatalf("artifact path = %q, want under %q", task.Artifacts[0].Path, dir)
	}
}

func TestManagerRejectsUnknownRecipe(t *testing.T) {
	m, _ := managerFor(t)
	if _, err := m.Submit(SubmitRequest{Recipe: "nope"}); err == nil {
		t.Fatal("an unknown recipe was accepted")
	}
	if _, err := m.Submit(SubmitRequest{Recipe: "echo", Args: map[string]string{"x": "y"}}); err == nil {
		t.Fatal("an unknown argument was accepted")
	}
}

func TestManagerListAndMissing(t *testing.T) {
	m, _ := managerFor(t)
	if _, ok := m.Status("nope"); ok {
		t.Fatal("a missing task was found")
	}
	if _, _, err := m.Logs("nope", 0, 10); err == nil {
		t.Fatal("logs of a missing task succeeded")
	}
	a, _ := m.Submit(SubmitRequest{Recipe: "echo"})
	b, _ := m.Submit(SubmitRequest{Recipe: "echo"})
	waitDone(t, m, a.ID)
	waitDone(t, m, b.ID)
	if list := m.List(); len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
}

// waitState polls until a task reaches state or the deadline passes.
func waitState(t *testing.T, m *Manager, id string, state TaskState) Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		task, ok := m.Status(id)
		if ok && task.State == state {
			return task
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s never reached %s: %+v", id, state, task)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// waitFileCount polls until path holds want bytes.
func waitFileCount(t *testing.T, path string, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, _ := os.ReadFile(path)
		if len(data) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q, want %d bytes", path, data, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func readString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// collectUntil reads chunks until want appears and reports the source of the
// first chunk and everything read.
func collectUntil(t *testing.T, ch <-chan LogChunk, want string, timeout time.Duration) (LogSource, string) {
	t.Helper()
	deadline := time.After(timeout)
	var buf strings.Builder
	var source LogSource
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed before %q; got %q", want, buf.String())
			}
			if source == "" {
				source = chunk.Source
			}
			buf.Write(chunk.Data)
			if strings.Contains(buf.String(), want) {
				return source, buf.String()
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q; got %q", want, buf.String())
		}
	}
}

func TestManagerStreamsOutputLive(t *testing.T) {
	m, _ := managerFor(t)
	gate := t.TempDir()
	task, err := m.Submit(SubmitRequest{Recipe: "gated", Args: map[string]string{"path": gate}})
	if err != nil {
		t.Fatal(err)
	}
	chunks, stop, err := m.Stream(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := os.WriteFile(filepath.Join(gate, "start"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	source, got := collectUntil(t, chunks, "one", 10*time.Second)
	if source != LogStdout || got != "one" {
		t.Fatalf("first chunk = %s %q", source, got)
	}
	if task, _ := m.Status(task.ID); task.State != StateRunning {
		t.Fatalf("task finished before the second stage: %+v", task)
	}
	if err := os.WriteFile(filepath.Join(gate, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	source, got = collectUntil(t, chunks, "two", 10*time.Second)
	if source != LogStderr || got != "two" {
		t.Fatalf("second chunk = %s %q", source, got)
	}
	// The job ends, so the subscription closes.
	select {
	case _, ok := <-chunks:
		if ok {
			t.Fatal("the stream stayed open after the task ended")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stream did not close after the task ended")
	}
	waitDone(t, m, task.ID)
}

func TestManagerPriorityOrder(t *testing.T) {
	m, ws, _ := managerWith(t, Config{Scheduler: SchedulerConfig{MaxConcurrent: 1}})
	if err := os.WriteFile(filepath.Join(ws, "gate"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := m.Submit(SubmitRequest{Recipe: "stamp", Args: map[string]string{"tag": "first"}})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, first.ID, StateRunning)
	low, err := m.Submit(SubmitRequest{Recipe: "stamp", Args: map[string]string{"tag": "low"}})
	if err != nil {
		t.Fatal(err)
	}
	high, err := m.Submit(SubmitRequest{Recipe: "stamp", Args: map[string]string{"tag": "high"}, Priority: 10})
	if err != nil {
		t.Fatal(err)
	}
	if task, _ := m.Status(high.ID); task.QueuePos != 1 {
		t.Fatalf("high priority position = %d, want 1", task.QueuePos)
	}
	if task, _ := m.Status(low.ID); task.QueuePos != 2 {
		t.Fatalf("low priority position = %d, want 2", task.QueuePos)
	}
	if err := os.Remove(filepath.Join(ws, "gate")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, low.ID, high.ID} {
		waitDone(t, m, id)
	}
	if order := readString(t, filepath.Join(ws, "order")); order != "firsthighlow" {
		t.Fatalf("run order = %q, want firsthighlow", order)
	}
}

func TestManagerConcurrencyLimit(t *testing.T) {
	m, ws, _ := managerWith(t, Config{Scheduler: SchedulerConfig{MaxConcurrent: 2}})
	if err := os.WriteFile(filepath.Join(ws, "hold"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		task, err := m.Submit(SubmitRequest{Recipe: "hold"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}
	waitFileCount(t, filepath.Join(ws, "starts"), 2)
	time.Sleep(100 * time.Millisecond)
	if data := readString(t, filepath.Join(ws, "starts")); len(data) != 2 {
		t.Fatalf("%d jobs started, want 2", len(data))
	}
	if stats := m.Stats(); stats.Running != 2 || stats.Queued != 2 {
		t.Fatalf("stats = %+v, want 2 running and 2 queued", stats)
	}
	if err := os.Remove(filepath.Join(ws, "hold")); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		waitDone(t, m, id)
	}
	waitFileCount(t, filepath.Join(ws, "starts"), 4)
}

func TestManagerCancelQueued(t *testing.T) {
	m, ws, _ := managerWith(t, Config{Scheduler: SchedulerConfig{MaxConcurrent: 1}})
	if err := os.WriteFile(filepath.Join(ws, "hold"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := m.Submit(SubmitRequest{Recipe: "hold"})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, a.ID, StateRunning)
	b, err := m.Submit(SubmitRequest{Recipe: "hold"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Cancel(b.ID); err != nil {
		t.Fatal(err)
	}
	if task := waitDone(t, m, b.ID); task.State != StateCanceled {
		t.Fatalf("canceled task = %+v", task)
	}
	if stats := m.Stats(); stats.Queued != 0 || stats.Running != 1 {
		t.Fatalf("stats = %+v after cancel", stats)
	}
	if err := m.Cancel(b.ID); err == nil {
		t.Fatal("cancelling a canceled task succeeded")
	}
	if err := os.Remove(filepath.Join(ws, "hold")); err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, a.ID)
}

func TestManagerQueueFull(t *testing.T) {
	m, ws, _ := managerWith(t, Config{Scheduler: SchedulerConfig{MaxConcurrent: 1, MaxQueue: 1}})
	if err := os.WriteFile(filepath.Join(ws, "hold"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := m.Submit(SubmitRequest{Recipe: "hold"})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, a.ID, StateRunning)
	b, err := m.Submit(SubmitRequest{Recipe: "hold"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Submit(SubmitRequest{Recipe: "hold"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("third submit = %v, want ErrQueueFull", err)
	}
	if err := m.Cancel(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(ws, "hold")); err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, a.ID)
}

func TestManagerCacheHit(t *testing.T) {
	m, ws, _ := managerWith(t, Config{Cache: NewResultCache(8, 1<<20)})
	first, err := m.Submit(SubmitRequest{Recipe: "count"})
	if err != nil {
		t.Fatal(err)
	}
	first = waitDone(t, m, first.ID)
	if first.CacheHit {
		t.Fatal("the first run was a cache hit")
	}
	second, err := m.Submit(SubmitRequest{Recipe: "count"})
	if err != nil {
		t.Fatal(err)
	}
	second = waitDone(t, m, second.ID)
	if !second.CacheHit {
		t.Fatalf("second run = %+v, want a cache hit", second)
	}
	if runs := readString(t, filepath.Join(ws, "runs")); runs != "x" {
		t.Fatalf("the cached run executed again: runs = %q", runs)
	}
	a, _, err := m.Logs(first.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := m.Logs(second.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) || !strings.Contains(string(a), "out") || !strings.Contains(string(a), "err") {
		t.Fatalf("logs = %q and %q", a, b)
	}
}

func TestManagerCacheKeyedByInput(t *testing.T) {
	m, ws, _ := managerWith(t, Config{Cache: NewResultCache(8, 1<<20)})
	submit := func(tag string) Task {
		task, err := m.Submit(SubmitRequest{Recipe: "tagged", Args: map[string]string{"tag": tag}})
		if err != nil {
			t.Fatal(err)
		}
		return waitDone(t, m, task.ID)
	}
	submit("a")
	if task := submit("a"); !task.CacheHit {
		t.Fatalf("the same input missed the cache: %+v", task)
	}
	if task := submit("b"); task.CacheHit {
		t.Fatalf("a different input hit the cache: %+v", task)
	}
	if runs := readString(t, filepath.Join(ws, "runs")); runs != "ab" {
		t.Fatalf("runs = %q, want ab", runs)
	}
}

func TestManagerConcurrentSubmitCancelLogs(t *testing.T) {
	m, _, _ := managerWith(t, Config{
		Scheduler: SchedulerConfig{MaxConcurrent: 2, MaxQueue: 16},
		Cache:     NewResultCache(16, 1<<20),
	})
	var mu sync.Mutex
	var ids []string
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			recipe := "echo"
			if i%3 == 0 {
				recipe = "slow"
			}
			task, err := m.Submit(SubmitRequest{Recipe: recipe, Priority: i % 3})
			if err != nil {
				return // a full queue is a valid answer
			}
			mu.Lock()
			ids = append(ids, task.ID)
			mu.Unlock()
			if chunks, stop, err := m.Stream(task.ID); err == nil {
				stop()
				_ = chunks
			}
			_, _, _ = m.Logs(task.ID, 0, 1024)
			_, _ = m.Status(task.ID)
			_ = m.List()
			_ = m.Stats()
			if i%2 == 0 {
				_ = m.Cancel(task.ID)
			}
		}(i)
	}
	wg.Wait()
	m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, id := range ids {
		if err := m.Wait(ctx, id); err != nil {
			t.Fatalf("task %s did not end: %v", id, err)
		}
	}
}

func TestManagerRequestTimeout(t *testing.T) {
	m, _ := managerFor(t)
	start := time.Now()
	task, err := m.Submit(SubmitRequest{Recipe: "slow", Limits: &Limits{Timeout: "150ms"}})
	if err != nil {
		t.Fatal(err)
	}
	task = waitDone(t, m, task.ID)
	if task.State != StateFailed {
		t.Fatalf("task = %+v, want failed after the timeout", task)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the timeout took %s", elapsed)
	}
}

func TestApplyRequestLimits(t *testing.T) {
	job := &Job{Limits: Limits{CPU: 4, Mem: 100, Timeout: "10s", MaxOutputBytes: 1000}}
	applyRequestLimits(job, &Limits{CPU: 2, Mem: 50, Timeout: "1h", MaxOutputBytes: 2000})
	if job.Limits.CPU != 2 || job.Limits.Mem != 50 || job.Limits.Timeout != "10s" || job.Limits.MaxOutputBytes != 1000 {
		t.Fatalf("widened limits = %+v", job.Limits)
	}
	open := &Job{}
	applyRequestLimits(open, &Limits{CPU: 2, Mem: 50, Timeout: "1s", MaxOutputBytes: 10})
	if open.Limits.CPU != 2 || open.Limits.Mem != 50 || open.Limits.Timeout != "1s" || open.Limits.MaxOutputBytes != 10 {
		t.Fatalf("request limits were dropped: %+v", open.Limits)
	}
	applyRequestLimits(open, nil)
}

func TestManagerCacheArtifacts(t *testing.T) {
	m, _, _ := managerWith(t, Config{Cache: NewResultCache(4, 1<<20)})
	first, err := m.Submit(SubmitRequest{Recipe: "artifact"})
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, first.ID)
	second, err := m.Submit(SubmitRequest{Recipe: "artifact"})
	if err != nil {
		t.Fatal(err)
	}
	second = waitDone(t, m, second.ID)
	if !second.CacheHit || len(second.Artifacts) != 1 || second.Artifacts[0].Size != 4 {
		t.Fatalf("cached task = %+v", second)
	}
	if data := readString(t, second.Artifacts[0].Path); data != "data" {
		t.Fatalf("cached artifact = %q", data)
	}
}
