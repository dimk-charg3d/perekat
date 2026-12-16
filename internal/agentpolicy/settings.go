package agentpolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/charg3d/perekat/internal/event"
)

// policyFile is the configuration an agent session reads at startup.
type policyFile struct {
	Profile      string   `json:"profile"`
	Roots        []string `json:"roots"`
	AllowedTools []string `json:"allowedTools"`
}

// Open builds the broker of a daemon: it reads agent_policy.json from dir,
// opens the audit log there and falls back to the read-only profile with the
// home folder as its root. paired tells whether a device is trusted.
func Open(dir string, bus *event.Bus, paired func(string) bool) (*Broker, error) {
	cfg := Config{Profile: ProfileReadOnly, Bus: bus, Paired: paired}

	data, err := os.ReadFile(filepath.Join(dir, "agent_policy.json"))
	switch {
	case err == nil:
		var pf policyFile
		if err := json.Unmarshal(data, &pf); err != nil {
			return nil, fmt.Errorf("agent_policy.json: %w", err)
		}
		if pf.Profile != "" {
			p, err := ParseProfile(pf.Profile)
			if err != nil {
				return nil, err
			}
			cfg.Profile = p
		}
		cfg.Roots = pf.Roots
		cfg.AllowedTools = pf.AllowedTools
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}

	if len(cfg.Roots) == 0 {
		if home, err := os.UserHomeDir(); err == nil {
			cfg.Roots = []string{home}
		}
	}
	audit, err := OpenAudit(filepath.Join(dir, "agent_audit.jsonl"))
	if err != nil {
		return nil, err
	}
	cfg.Audit = audit
	b := New(cfg)
	b.dir = dir
	return b, nil
}

// savePolicy writes pf to the broker's policy file, if it was opened from one.
// It replaces the file atomically so a crash never leaves half a policy.
func (b *Broker) savePolicy(pf policyFile) error {
	if b.dir == "" {
		return nil
	}
	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(b.dir, "agent_policy.json")
	tmp, err := os.CreateTemp(b.dir, ".agent_policy-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Close closes the audit log.
func (b *Broker) Close() error {
	if b.audit == nil {
		return nil
	}
	return b.audit.Close()
}
