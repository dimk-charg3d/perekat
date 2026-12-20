package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Profile is a named overlay of the per-user configuration files: a preset
// for a way of working. Applying one sets only the keys it names; every other
// key, namespace and file stays as it is.
type Profile struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Files       []ProfileFile `json:"files"`
}

// ProfileFile is one file a profile touches.
type ProfileFile struct {
	// Name is the file in the configuration directory, for example
	// "modules.json" or "agent_policy.json".
	Name string `json:"name"`
	// Values are deep-merged into the file's JSON object.
	Values Config `json:"values"`
}

// Placeholders a profile may use in a string value. They are expanded from
// ApplyOptions when the profile is applied.
const (
	PlaceholderHome = "${HOME}"
	PlaceholderCWD  = "${CWD}"
)

// profiles are the built-in presets. They mirror the access profiles the
// permission broker already knows (read-only, workspace, interactive) so the
// daemon, the CLI and the settings file speak one vocabulary:
//
//   - read-only: look and read, change nothing;
//   - interactive: ask a person before every change;
//   - trusted-home: work inside the home folder without asking for writes;
//   - ci-headless: work inside the current folder, no person to ask.
var profiles = []Profile{
	{
		Name:        "read-only",
		Description: "an agent may look and read, but change nothing",
		Files: []ProfileFile{
			{Name: "modules.json", Values: Config{
				"version": Version,
				"modules": map[string]any{"agent": map[string]any{
					"profile":      "read-only",
					"roots":        []any{PlaceholderHome},
					"allowedTools": []any{},
				}},
			}},
			{Name: "agent_policy.json", Values: Config{
				"profile":      "read-only",
				"roots":        []any{PlaceholderHome},
				"allowedTools": []any{},
			}},
		},
	},
	{
		Name:        "interactive",
		Description: "an agent asks a person before every change",
		Files: []ProfileFile{
			{Name: "modules.json", Values: Config{
				"version": Version,
				"modules": map[string]any{"agent": map[string]any{
					"profile":      "interactive",
					"roots":        []any{PlaceholderHome},
					"allowedTools": []any{},
				}},
			}},
			{Name: "agent_policy.json", Values: Config{
				"profile":      "interactive",
				"roots":        []any{PlaceholderHome},
				"allowedTools": []any{},
			}},
		},
	},
	{
		Name:        "trusted-home",
		Description: "an agent may change files inside the home folder",
		Files: []ProfileFile{
			{Name: "modules.json", Values: Config{
				"version": Version,
				"modules": map[string]any{"agent": map[string]any{
					"profile":      "workspace",
					"roots":        []any{PlaceholderHome},
					"allowedTools": []any{},
				}},
			}},
			{Name: "agent_policy.json", Values: Config{
				"profile":      "workspace",
				"roots":        []any{PlaceholderHome},
				"allowedTools": []any{},
			}},
		},
	},
	{
		Name:        "ci-headless",
		Description: "an agent works in the current folder with nobody to ask",
		Files: []ProfileFile{
			{Name: "modules.json", Values: Config{
				"version": Version,
				"modules": map[string]any{"agent": map[string]any{
					"profile":      "workspace",
					"roots":        []any{PlaceholderCWD},
					"allowedTools": []any{},
				}},
			}},
			{Name: "agent_policy.json", Values: Config{
				"profile":      "workspace",
				"roots":        []any{PlaceholderCWD},
				"allowedTools": []any{},
			}},
		},
	},
}

// Profiles lists the built-in profiles by name.
func Profiles() []Profile {
	out := make([]Profile, len(profiles))
	copy(out, profiles)
	return out
}

// LookupProfile finds a built-in profile by name.
func LookupProfile(name string) (Profile, bool) {
	name = strings.TrimSpace(name)
	for _, p := range profiles {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

// ValidateProfileName checks a profile name before it is looked up or shown.
func ValidateProfileName(name string) error {
	if name == "" {
		return errors.New("no profile name given")
	}
	if name != strings.ToLower(name) || strings.ContainsAny(name, " /\\.") {
		return fmt.Errorf("invalid profile name %q (lowercase letters, digits and dashes)", name)
	}
	return nil
}

// ApplyOptions say where a profile is applied and how paths are expanded.
type ApplyOptions struct {
	// Dir is the per-user configuration directory. Required.
	Dir string
	// Home and CWD replace PlaceholderHome and PlaceholderCWD. Empty means
	// the current user's home and working directory.
	Home string
	CWD  string
	// DryRun reports what would change without writing.
	DryRun bool
}

// FileReport is what one file did during ApplyProfile.
type FileReport struct {
	Name    string   `json:"name"`
	Path    string   `json:"path"`
	Changed bool     `json:"changed"`
	Written bool     `json:"written"`
	Set     []string `json:"set,omitempty"`
	Kept    []string `json:"kept,omitempty"`
}

// ApplyReport is the outcome of ApplyProfile.
type ApplyReport struct {
	Profile string       `json:"profile"`
	Files   []FileReport `json:"files"`
}

// Changed reports whether any file changed.
func (r ApplyReport) Changed() bool {
	for _, f := range r.Files {
		if f.Changed {
			return true
		}
	}
	return false
}

// ApplyProfile merges a named profile into the configuration directory. Files
// keep every key the profile does not name, and a second apply changes
// nothing.
func ApplyProfile(name string, opts ApplyOptions) (ApplyReport, error) {
	if err := ValidateProfileName(name); err != nil {
		return ApplyReport{}, err
	}
	if opts.Dir == "" {
		return ApplyReport{}, errors.New("no configuration directory")
	}
	profile, ok := LookupProfile(name)
	if !ok {
		names := make([]string, 0, len(profiles))
		for _, p := range profiles {
			names = append(names, p.Name)
		}
		return ApplyReport{}, fmt.Errorf("unknown profile %q (want one of %s)", name, strings.Join(names, ", "))
	}
	home := opts.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	cwd := opts.CWD
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	report := ApplyReport{Profile: name}
	for _, file := range profile.Files {
		fr, err := applyProfileFile(opts.Dir, file, home, cwd, opts.DryRun)
		if err != nil {
			return report, err
		}
		report.Files = append(report.Files, fr)
	}
	return report, nil
}

func applyProfileFile(dir string, file ProfileFile, home, cwd string, dryRun bool) (FileReport, error) {
	path := filepath.Join(dir, file.Name)
	fr := FileReport{Name: file.Name, Path: path}

	if file.Name == "modules.json" {
		// Open migrates an old flat settings file first, so the merge below
		// always works on the versioned shape.
		if _, err := Open(path); err != nil {
			return fr, err
		}
	}
	before, err := LoadConfig(path)
	if err != nil {
		return fr, err
	}
	after := before.Clone()
	values := Config(expandValue(map[string]any(file.Values), home, cwd).(map[string]any))
	merge := after.Merge(values)
	fr.Set, fr.Kept = merge.Set, merge.Kept

	if file.Name == "modules.json" {
		if err := after.Validate(Schema{Settings: true}); err != nil {
			return fr, fmt.Errorf("%s: profile would make it invalid: %w", file.Name, err)
		}
	}
	beforeJSON, err := before.Marshal()
	if err != nil {
		return fr, err
	}
	afterJSON, err := after.Marshal()
	if err != nil {
		return fr, err
	}
	fr.Changed = string(beforeJSON) != string(afterJSON)
	if !fr.Changed || dryRun {
		sort.Strings(fr.Set)
		sort.Strings(fr.Kept)
		return fr, nil
	}
	if err := after.Save(path); err != nil {
		return fr, err
	}
	fr.Written = true
	return fr, nil
}

// expandValue replaces the profile placeholders in every string.
func expandValue(v any, home, cwd string) any {
	switch x := v.(type) {
	case string:
		x = strings.ReplaceAll(x, PlaceholderHome, home)
		return strings.ReplaceAll(x, PlaceholderCWD, cwd)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = expandValue(val, home, cwd)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = expandValue(val, home, cwd)
		}
		return out
	default:
		return v
	}
}
