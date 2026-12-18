package main

import (
	"strings"
	"testing"
)

func TestAgentCommandUsage(t *testing.T) {
	if err := agentCommand(nil); err == nil || !strings.Contains(err.Error(), "agent policy") {
		t.Errorf("empty command error = %v", err)
	}
	if err := agentCommand([]string{"nope"}); err == nil || !strings.Contains(err.Error(), "unknown agent command") {
		t.Errorf("unknown command error = %v", err)
	}
	if err := agentPolicy([]string{"superuser"}); err == nil || !strings.Contains(err.Error(), "read-only, workspace or interactive") {
		t.Errorf("unknown profile error = %v", err)
	}
	if err := agentPolicy([]string{"workspace", "extra"}); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("too many arguments error = %v", err)
	}
}
