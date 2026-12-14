package ipc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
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
