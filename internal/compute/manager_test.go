package compute

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// managerFor builds a manager whose catalog has one echo recipe and one slow
// recipe.
func managerFor(t *testing.T) (*Manager, string) {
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
		},
	}
	dir := filepath.Join(t.TempDir(), "compute")
	m, err := NewManager(cat, &Runner{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, dir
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
