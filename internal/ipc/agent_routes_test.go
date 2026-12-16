package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
)

// newAgentAPI serves the local API with a real broker over a temporary root.
func newAgentAPI(t *testing.T, profile agentpolicy.Profile) (*httptest.Server, *agentpolicy.Broker, string) {
	t.Helper()
	c := newTestCore(t)
	root := t.TempDir()
	audit, err := agentpolicy.OpenAudit(filepath.Join(t.TempDir(), "agent_audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { audit.Close() })
	b := agentpolicy.New(agentpolicy.Config{Profile: profile, Roots: []string{root}, Audit: audit, Timeout: 5 * time.Second})
	srv := httptest.NewServer(Handler(c, WithAgent(b)))
	t.Cleanup(srv.Close)
	return srv, b, root
}

func postJSON(t *testing.T, url string, in any, out any) *http.Response {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode: %v", err)
		}
	} else {
		resp.Body.Close()
	}
	return resp
}

func TestAgentPolicyRoute(t *testing.T) {
	srv, _, root := newAgentAPI(t, agentpolicy.ProfileReadOnly)
	var got struct {
		Profile string   `json:"profile"`
		Roots   []string `json:"roots"`
	}
	getJSON(t, srv.URL+"/agent/policy", &got)
	if got.Profile != "read-only" || len(got.Roots) != 1 || got.Roots[0] != root {
		t.Fatalf("policy = %+v", got)
	}
}

func TestAgentAuthorizeAllowAndDeny(t *testing.T) {
	srv, _, root := newAgentAPI(t, agentpolicy.ProfileReadOnly)

	var res agentpolicy.Result
	resp := postJSON(t, srv.URL+"/agent/approvals", agentpolicy.Request{
		Tool: "fs_read", Action: agentpolicy.ActionRead, Path: filepath.Join(root, "a.txt"),
	}, &res)
	if resp.StatusCode != http.StatusOK || res.Decision != agentpolicy.Allow {
		t.Fatalf("read: %d %+v", resp.StatusCode, res)
	}

	res = agentpolicy.Result{}
	postJSON(t, srv.URL+"/agent/approvals", agentpolicy.Request{
		Tool: "fs_write", Action: agentpolicy.ActionWrite, Path: filepath.Join(root, "a.txt"),
	}, &res)
	if res.Decision != agentpolicy.Deny {
		t.Fatalf("write = %+v, want deny", res)
	}
}

func TestAgentApprovalIsDecidedOverIPC(t *testing.T) {
	srv, b, root := newAgentAPI(t, agentpolicy.ProfileInteractive)

	answer := make(chan agentpolicy.Result, 1)
	go func() {
		var res agentpolicy.Result
		postJSON(t, srv.URL+"/agent/approvals", agentpolicy.Request{
			DeviceID: "d1", Tool: "fs_write", Action: agentpolicy.ActionWrite, Path: filepath.Join(root, "x"),
		}, &res)
		answer <- res
	}()

	// The window would listen on approval.requested; here we poll.
	id := waitApproval(t, b)
	var decided agentpolicy.Approval
	resp := postJSON(t, srv.URL+"/agent/approvals/"+id+"/decide", map[string]string{"choice": "allow_once"}, &decided)
	if resp.StatusCode != http.StatusOK || decided.Decision != agentpolicy.Allow {
		t.Fatalf("decide: %d %+v", resp.StatusCode, decided)
	}

	select {
	case res := <-answer:
		if res.Decision != agentpolicy.Allow {
			t.Fatalf("authorize = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("authorize did not return")
	}
}

func TestAgentApprovalUnknown(t *testing.T) {
	srv, _, _ := newAgentAPI(t, agentpolicy.ProfileInteractive)
	resp := postJSON(t, srv.URL+"/agent/approvals/nope/decide", map[string]string{"choice": "deny"}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	resp = postJSON(t, srv.URL+"/agent/approvals/nope/decide", map[string]string{"choice": "maybe"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad choice status = %d, want 400", resp.StatusCode)
	}
}

func TestAgentAuditRoute(t *testing.T) {
	srv, _, root := newAgentAPI(t, agentpolicy.ProfileReadOnly)
	var res agentpolicy.Result
	postJSON(t, srv.URL+"/agent/approvals", agentpolicy.Request{
		Tool: "fs_read", Action: agentpolicy.ActionRead, Path: filepath.Join(root, "a"),
	}, &res)

	var entries []agentpolicy.AuditEntry
	getJSON(t, srv.URL+"/agent/audit?offset=0&limit=10", &entries)
	if len(entries) != 1 || entries[0].Tool != "fs_read" || entries[0].Decision != "allow" {
		t.Fatalf("audit = %+v", entries)
	}
}

func TestClipboardPostRejectsEmpty(t *testing.T) {
	srv, _, _ := newAgentAPI(t, agentpolicy.ProfileWorkspace)
	resp := postJSON(t, srv.URL+"/clipboard", map[string]string{"text": ""}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestNotifyRejectsUnknownDevice(t *testing.T) {
	srv, _, _ := newAgentAPI(t, agentpolicy.ProfileWorkspace)
	resp := postJSON(t, srv.URL+"/notify", map[string]string{"device": "nobody", "title": "hi"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

// waitApproval waits for a pending approval and returns its id.
func waitApproval(t *testing.T, b *agentpolicy.Broker) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if list := b.Pending(); len(list) > 0 {
			return list[0].ID
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no pending approval")
	return ""
}

func TestAgentPolicySave(t *testing.T) {
	srv, b, _ := newAgentAPI(t, agentpolicy.ProfileReadOnly)
	root := t.TempDir()
	resp := doJSON(t, http.MethodPut, srv.URL+"/agent/policy", map[string]any{
		"policy": "workspace", "roots": []string{root}, "recipes": []string{"build"},
	})
	wantStatus(t, resp, http.StatusOK)
	if b.Profile() != agentpolicy.ProfileWorkspace || len(b.Roots()) != 1 || b.Roots()[0] != root {
		t.Fatalf("broker policy = %v %v", b.Profile(), b.Roots())
	}

	var got struct {
		Profile string   `json:"profile"`
		Policy  string   `json:"policy"`
		Roots   []string `json:"roots"`
		Recipes []string `json:"recipes"`
	}
	getJSON(t, srv.URL+"/agent/policy", &got)
	if got.Profile != "workspace" || got.Policy != "workspace" || len(got.Roots) != 1 || got.Roots[0] != root || len(got.Recipes) != 1 || got.Recipes[0] != "build" {
		t.Fatalf("GET /agent/policy = %+v", got)
	}

	resp = doJSON(t, http.MethodPut, srv.URL+"/agent/policy", map[string]any{"policy": "root"})
	wantStatus(t, resp, http.StatusBadRequest)
	resp = doJSON(t, http.MethodPut, srv.URL+"/agent/policy", map[string]any{"policy": "workspace", "roots": []string{"relative"}})
	wantStatus(t, resp, http.StatusBadRequest)
}

// TestAgentPolicySurvivesRestart checks that a saved policy is written to the
// daemon's directory, not only kept in memory.
func TestAgentPolicyPersists(t *testing.T) {
	dir := t.TempDir()
	b, err := agentpolicy.Open(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(newTestCore(t), WithAgent(b)))
	root := t.TempDir()
	resp := doJSON(t, http.MethodPut, srv.URL+"/agent/policy", map[string]any{"policy": "interactive", "roots": []string{root}})
	wantStatus(t, resp, http.StatusOK)
	srv.Close()
	b.Close()

	again, err := agentpolicy.Open(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.Profile() != agentpolicy.ProfileInteractive || len(again.Roots()) != 1 || again.Roots()[0] != root {
		t.Fatalf("reloaded = %v %v", again.Profile(), again.Roots())
	}
}

func TestAgentTasksRoute(t *testing.T) {
	c := newTestCore(t)
	dir := t.TempDir()
	recipes := `{"echo":{"argv":["sh","-c","printf hello"]}}`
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

	var submitted compute.Task
	postJSON(t, srv.URL+"/compute/submit", compute.SubmitRequest{Recipe: "echo"}, &submitted)

	var got AgentTasks
	getJSON(t, srv.URL+"/agent/tasks", &got)
	if len(got.Services) != 1 || got.Services[0] != "perekat.health" {
		t.Fatalf("services = %v", got.Services)
	}
	if len(got.Compute) != 1 || got.Compute[0].ID != submitted.ID {
		t.Fatalf("compute = %+v", got.Compute)
	}
	if got.Tasks == nil {
		t.Fatal("tasks is null, want an empty array")
	}
}

func TestAgentTasksWithoutCompute(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t)))
	defer srv.Close()
	var got AgentTasks
	getJSON(t, srv.URL+"/agent/tasks", &got)
	if got.Compute == nil || len(got.Compute) != 0 {
		t.Fatalf("compute = %+v, want an empty array", got.Compute)
	}
}

// fakeMCP is the MCP bridge as the routes see it.
type fakeMCP struct {
	status MCPStatus
	err    error
	check  MCPCheck
	set    bool
}

func (f *fakeMCP) Status() MCPStatus { return f.status }
func (f *fakeMCP) SetHTTP(on bool) (MCPStatus, error) {
	f.set = on
	if f.err != nil {
		return MCPStatus{}, f.err
	}
	f.status.HTTP = on
	return f.status, nil
}
func (f *fakeMCP) Check(context.Context) MCPCheck { return f.check }

func TestAgentMCPRoutes(t *testing.T) {
	c := newTestCore(t)
	bridge := &fakeMCP{status: MCPStatus{HTTP: false, Addr: "127.0.0.1:8717", Token: "tok"}, check: MCPCheck{OK: true}}
	srv := httptest.NewServer(Handler(c, WithMCP(bridge)))
	defer srv.Close()

	var status MCPStatus
	getJSON(t, srv.URL+"/agent/mcp", &status)
	if status.Addr != "127.0.0.1:8717" || status.Token != "tok" || status.HTTP {
		t.Fatalf("status = %+v", status)
	}

	resp := doJSON(t, http.MethodPut, srv.URL+"/agent/mcp", map[string]bool{"http": true})
	wantStatus(t, resp, http.StatusOK)
	if !bridge.set {
		t.Fatal("PUT /agent/mcp did not reach the bridge")
	}
	getJSON(t, srv.URL+"/agent/mcp", &status)
	if !status.HTTP {
		t.Fatalf("status after PUT = %+v", status)
	}

	var check MCPCheck
	resp = doJSON(t, http.MethodPost, srv.URL+"/agent/mcp/check", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("check status = %d", resp.StatusCode)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&check); err != nil {
		t.Fatal(err)
	}
	if !check.OK {
		t.Fatalf("check = %+v", check)
	}
}

func TestAgentMCPUnavailable(t *testing.T) {
	srv := httptest.NewServer(Handler(newTestCore(t)))
	defer srv.Close()
	for _, call := range []struct{ method, path string }{
		{http.MethodGet, "/agent/mcp"},
		{http.MethodPut, "/agent/mcp"},
		{http.MethodPost, "/agent/mcp/check"},
	} {
		resp := doJSON(t, call.method, srv.URL+call.path, map[string]bool{"http": false})
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s %s = %d, want 503", call.method, call.path, resp.StatusCode)
		}
		resp.Body.Close()
	}
}
