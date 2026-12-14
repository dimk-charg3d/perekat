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
	return New(cfg), nil
}

// Close closes the audit log.
func (b *Broker) Close() error {
	if b.audit == nil {
		return nil
	}
	return b.audit.Close()
}
