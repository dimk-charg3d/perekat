package ipc

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/compute"
)

func newComputeAPI(t *testing.T) (*httptest.Server, *compute.Manager) {
	t.Helper()
	c := newTestCore(t)
	dir := t.TempDir()
	recipes := `{"echo":{"argv":["sh","-c","printf hello"]},"slow":{"argv":["sh","-c","sleep 10"]}}`
	if err := os.WriteFile(filepath.Join(dir, "recipes.json"), []byte(recipes), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := compute.LoadCatalog(filepath.Join(dir, "recipes.json"), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := compute.NewManager(cat, &compute.Runner{}, filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	srv := httptest.NewServer(Handler(c, WithCompute(m)))
	t.Cleanup(srv.Close)
	return srv, m
}

func TestComputeRoutes(t *testing.T) {
	srv, m := newComputeAPI(t)

	var recipes []compute.Info
	getJSON(t, srv.URL+"/compute/recipes", &recipes)
	if len(recipes) != 2 || recipes[0].Name != "echo" || recipes[1].Name != "slow" {
		t.Fatalf("recipes = %+v", recipes)
	}

	var task compute.Task
	postJSON(t, srv.URL+"/compute/submit", compute.SubmitRequest{Recipe: "echo"}, &task)
	if task.ID == "" {
		t.Fatal("no task id")
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		var got compute.Task
		getJSON(t, srv.URL+"/compute/tasks/"+task.ID, &got)
		if got.State == compute.StateDone {
			break
		}
		if got.State == compute.StateFailed {
			t.Fatalf("task failed: %+v", got)
		}
		if time.Now().After(deadline) {
			t.Fatalf("task did not finish: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}

	var logs struct {
		Data []byte `json:"data"`
		More bool   `json:"more"`
	}
	getJSON(t, srv.URL+"/compute/tasks/"+task.ID+"/logs?offset=0&limit=100", &logs)
	if string(logs.Data) != "hello" || logs.More {
		t.Fatalf("logs = %q more=%v", logs.Data, logs.More)
	}

	resp := postJSON(t, srv.URL+"/compute/tasks/"+task.ID+"/cancel", nil, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("cancel of a done task = %d, want 409", resp.StatusCode)
	}

	var list []compute.Task
	getJSON(t, srv.URL+"/compute/tasks", &list)
	if len(list) != 1 {
		t.Fatalf("tasks = %+v", list)
	}
	_ = m
}

func TestComputeCancelRoute(t *testing.T) {
	srv, m := newComputeAPI(t)
	var task compute.Task
	postJSON(t, srv.URL+"/compute/submit", compute.SubmitRequest{Recipe: "slow"}, &task)

	// Wait until it runs so the cancel reaches a live process.
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := m.Status(task.ID)
		if got.State == compute.StateRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task never ran: %+v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
	resp := postJSON(t, srv.URL+"/compute/tasks/"+task.ID+"/cancel", nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel = %d", resp.StatusCode)
	}
}

func TestComputeMissingTask(t *testing.T) {
	srv, _ := newComputeAPI(t)
	resp, err := http.Get(srv.URL + "/compute/tasks/nope")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestComputeUnavailable(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t)))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/compute/recipes")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(string(mustRead(t, resp)), "not configured") {
		t.Fatal("the answer does not explain the failure")
	}
}

func mustRead(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestComputeBackendFor(t *testing.T) {
	c := newTestCore(t)
	if _, err := computeBackendFor(c, nil, ""); err == nil {
		t.Fatal("local compute without a manager was accepted")
	}
	if _, err := computeBackendFor(c, nil, "adb:abc"); err == nil {
		t.Fatal("compute over adb was accepted")
	}
	b, err := computeBackendFor(c, nil, "tablet")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.(remoteCompute); !ok {
		t.Fatalf("backend = %T, want remoteCompute", b)
	}
}
