package agentpolicy

import (
	"path/filepath"
	"testing"
)

func TestSetPolicyPersists(t *testing.T) {
	dir := t.TempDir()
	b, err := Open(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	root := t.TempDir()
	want := Policy{Profile: ProfileWorkspace, Roots: []string{root}, AllowedTools: []string{"build"}}
	if err := b.SetPolicy(want); err != nil {
		t.Fatal(err)
	}
	got := b.Policy()
	if got.Profile != want.Profile || len(got.Roots) != 1 || got.Roots[0] != root || len(got.AllowedTools) != 1 || got.AllowedTools[0] != "build" {
		t.Fatalf("policy = %+v, want %+v", got, want)
	}
	// A decision uses the new profile and roots at once.
	if d, _ := b.Authorize(t.Context(), Request{Tool: "fs_write", Action: ActionWrite, Path: filepath.Join(root, "a")}); d != Allow {
		t.Fatalf("write after SetPolicy = %v, want allow", d)
	}

	b.Close()
	again, err := Open(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	reloaded := again.Policy()
	if reloaded.Profile != want.Profile || len(reloaded.Roots) != 1 || reloaded.Roots[0] != root || len(reloaded.AllowedTools) != 1 {
		t.Fatalf("reloaded policy = %+v, want %+v", reloaded, want)
	}
}

func TestSetPolicyRejectsBadInput(t *testing.T) {
	b := testBroker(t, Config{Profile: ProfileReadOnly})
	if err := b.SetPolicy(Policy{Profile: "root"}); err == nil {
		t.Fatal("unknown profile was accepted")
	}
	if err := b.SetPolicy(Policy{Profile: ProfileWorkspace, Roots: []string{"relative/dir"}}); err == nil {
		t.Fatal("relative root was accepted")
	}
	if got := b.Profile(); got != ProfileReadOnly {
		t.Fatalf("profile changed to %v after a rejected policy", got)
	}
}
