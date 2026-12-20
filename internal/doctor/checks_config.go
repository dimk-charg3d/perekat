package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/settings"
)

// maxAuditSize is where the agent audit log is suggested for rotation.
const maxAuditSize = 64 << 20

// checkSettings verifies that the JSON files the daemon reads are valid and
// that the settings format is not newer than this build understands.
func checkSettings(ctx context.Context, env *Env) result {
	res := newResult("settings")
	problems := 0
	warnings := 0

	modules := filepath.Join(env.ConfigDir, "modules.json")
	if data, err := env.readFile(modules); err == nil {
		var doc struct {
			Version int            `json:"version"`
			Modules map[string]any `json:"modules"`
		}
		switch err := json.Unmarshal(data, &doc); {
		case err != nil:
			res.detail("modules.json", "invalid JSON: "+err.Error())
			problems++
		case doc.Version > settings.Version:
			res.detail("modules.json", fmt.Sprintf("version %d is newer than %d", doc.Version, settings.Version))
			problems++
		case doc.Version == 0:
			res.detail("modules.json", "legacy format without a version; the daemon migrates it")
			warnings++
		default:
			res.detail("modules.json", fmt.Sprintf("version %d, %d namespace(s)", doc.Version, len(doc.Modules)))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		res.detail("modules.json", err.Error())
		problems++
	}

	for _, name := range []string{"settings.json", "identity.json"} {
		path := filepath.Join(env.ConfigDir, name)
		data, err := env.readFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			res.detail(name, err.Error())
			problems++
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			res.detail(name, "invalid JSON: "+err.Error())
			problems++
			continue
		}
		if name == "identity.json" {
			if id, _ := doc["id"].(string); id == "" {
				res.detail(name, "no device id")
				problems++
				continue
			}
		}
		res.detail(name, "ok")
	}

	switch {
	case problems > 0:
		return res.finish(StatusFail, "%d settings file(s) are invalid or too new", problems).
			withFix("move the broken file to <name>.bak and restart the daemon; the defaults are recreated")
	case warnings > 0:
		return res.finish(StatusWarn, "%d settings file(s) use an old format", warnings).
			withFix("restart the daemon so it migrates the settings")
	default:
		return res.finish(StatusOK, "settings files are valid")
	}
}

// checkAgentPolicy verifies the agent policy and the size of its audit log.
func checkAgentPolicy(ctx context.Context, env *Env) result {
	res := newResult("agent-policy")
	path := filepath.Join(env.ConfigDir, "agent_policy.json")
	res.detail("path", path)

	data, err := env.readFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return res.finish(StatusOK, "no agent policy; the daemon uses the read-only profile")
	}
	if err != nil {
		return res.finish(StatusFail, "cannot read agent_policy.json: %v", err)
	}
	var doc struct {
		Profile      string   `json:"profile"`
		Roots        []string `json:"roots"`
		AllowedTools []string `json:"allowedTools"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return res.finish(StatusFail, "agent_policy.json is not valid JSON: %v", err).
			withFix("fix or move away " + path)
	}
	profile := doc.Profile
	if profile == "" {
		profile = string(agentpolicy.ProfileReadOnly)
	}
	if _, err := agentpolicy.ParseProfile(profile); err != nil {
		return res.finish(StatusFail, "agent_policy.json names an unknown profile %q", profile).
			withFix("edit " + path + " and use one of the known profiles")
	}
	res.detail("profile", profile)
	res.detail("roots", len(doc.Roots))

	var missing []string
	for _, root := range doc.Roots {
		info, err := env.stat(root)
		switch {
		case errors.Is(err, os.ErrNotExist):
			missing = append(missing, root)
		case err != nil:
			return res.finish(StatusFail, "cannot read agent root %s: %v", root, err)
		case !info.IsDir():
			return res.finish(StatusFail, "agent root %s is not a directory", root).
				withFix("edit " + path)
		}
	}
	if len(missing) > 0 {
		res.detail("missingRoots", missing)
		res.repair = func(ctx context.Context, env *Env) error {
			for _, root := range missing {
				if err := env.mkdirAll(root, 0o755); err != nil {
					return err
				}
			}
			return nil
		}
		return res.finish(StatusWarn, "%d agent root(s) do not exist", len(missing)).
			withFix("mkdir -p " + missing[0])
	}

	audit := filepath.Join(env.ConfigDir, "agent_audit.jsonl")
	if info, err := env.stat(audit); err == nil {
		res.detail("auditBytes", info.Size())
		if info.Size() > maxAuditSize {
			return res.finish(StatusWarn, "the agent audit log is larger than %d MiB", maxAuditSize>>20).
				withFix("rotate " + audit)
		}
	}
	return res.finish(StatusOK, "agent policy is valid (grants are in memory only, nothing is stored on disk)")
}
