// Package compute runs allowlisted recipes for agents and other devices.
//
// A recipe is a fixed argv with typed placeholders. There is no shell unless a
// recipe asks for one and the user enabled it. Jobs get resource limits, an
// empty environment and their own working directory; their input, output and
// artifacts can be carried by multiplexed streams.
package compute

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// InputKind is the type of one recipe argument.
type InputKind string

const (
	InputFile     InputKind = "file"
	InputPath     InputKind = "path"
	InputDuration InputKind = "duration"
	InputText     InputKind = "text"
	InputInt      InputKind = "int"
	InputEnum     InputKind = "enum"
)

// Input describes one placeholder of a recipe.
type Input struct {
	Kind     InputKind `json:"kind"`
	Values   []string  `json:"values,omitempty"`
	Optional bool      `json:"optional,omitempty"`
	MaxLen   int       `json:"maxLen,omitempty"`
}

// Limits bound one job.
type Limits struct {
	CPU            float64 `json:"cpu,omitempty"` // cores
	Mem            int64   `json:"mem,omitempty"` // bytes
	Timeout        string  `json:"timeout,omitempty"`
	MaxOutputBytes int64   `json:"maxOutputBytes,omitempty"`
}

// Duration parses the timeout, or returns fallback when it is empty.
func (l Limits) Duration(fallback time.Duration) (time.Duration, error) {
	if l.Timeout == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(l.Timeout)
	if err != nil {
		return 0, fmt.Errorf("bad timeout %q: %w", l.Timeout, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("bad timeout %q", l.Timeout)
	}
	return d, nil
}

// Recipe is one allowlisted program.
type Recipe struct {
	Description string           `json:"description"`
	Argv        []string         `json:"argv"`
	Inputs      map[string]Input `json:"inputs,omitempty"`
	Limits      Limits           `json:"limits,omitempty"`
	// Network is "none" to run without a network; empty allows it.
	Network string `json:"network,omitempty"`
	// Shell is the argv prefix used to run Argv as a command line. It is only
	// honoured when the catalog was built with AllowShell.
	Shell     []string `json:"shell,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
}

// Info is a recipe as listed to an agent, without its implementation.
type Info struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Inputs      map[string]Input `json:"inputs,omitempty"`
	Limits      Limits           `json:"limits,omitempty"`
	Network     string           `json:"network,omitempty"`
	Artifacts   []string         `json:"artifacts,omitempty"`
}

// Job is a resolved recipe, ready to run.
type Job struct {
	Recipe    string
	Argv      []string
	Dir       string
	Workspace string
	Limits    Limits
	Network   string
	Artifacts []string
}

// Catalog is the set of recipes this device accepts.
type Catalog struct {
	recipes    map[string]Recipe
	workspace  string
	allowShell bool
}

// LoadCatalog reads recipes.json from path. workspace is the only folder that
// file and path inputs may name.
func LoadCatalog(path, workspace string, allowShell bool) (*Catalog, error) {
	if workspace == "" {
		return nil, errors.New("compute: empty workspace")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	c := &Catalog{recipes: map[string]Recipe{}, workspace: abs, allowShell: allowShell}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &c.recipes); err != nil {
		return nil, fmt.Errorf("recipes.json: %w", err)
	}
	for name, r := range c.recipes {
		if err := validateRecipe(name, r); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func validateRecipe(name string, r Recipe) error {
	if name == "" || strings.ContainsAny(name, " \t\n/\\") {
		return fmt.Errorf("compute: bad recipe name %q", name)
	}
	if len(r.Argv) == 0 {
		return fmt.Errorf("compute: recipe %q has no argv", name)
	}
	if r.Network != "" && r.Network != "none" {
		return fmt.Errorf("compute: recipe %q has unknown network %q", name, r.Network)
	}
	for _, a := range append(append([]string{}, r.Argv...), r.Artifacts...) {
		for _, ph := range placeholders(a) {
			if _, ok := r.Inputs[ph]; !ok {
				return fmt.Errorf("compute: recipe %q uses undeclared placeholder {%s}", name, ph)
			}
		}
	}
	for in, spec := range r.Inputs {
		switch spec.Kind {
		case InputFile, InputPath, InputDuration, InputText, InputInt:
		case InputEnum:
			if len(spec.Values) == 0 {
				return fmt.Errorf("compute: recipe %q enum %q has no values", name, in)
			}
		default:
			return fmt.Errorf("compute: recipe %q input %q has unknown kind %q", name, in, spec.Kind)
		}
	}
	return nil
}

// Workspace returns the folder jobs may touch.
func (c *Catalog) Workspace() string { return c.workspace }

// Get returns one recipe.
func (c *Catalog) Get(name string) (Recipe, bool) {
	r, ok := c.recipes[name]
	return r, ok
}

// List describes every recipe, sorted by name.
func (c *Catalog) List() []Info {
	out := make([]Info, 0, len(c.recipes))
	for name, r := range c.recipes {
		out = append(out, Info{
			Name: name, Description: r.Description, Inputs: r.Inputs,
			Limits: r.Limits, Network: r.Network, Artifacts: r.Artifacts,
		})
	}
	sortInfo(out)
	return out
}

func sortInfo(list []Info) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].Name < list[j-1].Name; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

var durationPattern = regexp.MustCompile(`^\d{1,6}(s|ms)$`)

// Resolve checks args against the recipe and substitutes them. It rejects
// unknown arguments, missing required ones, bad types and paths outside the
// workspace.
func (c *Catalog) Resolve(name string, args map[string]string) (*Job, error) {
	r, ok := c.recipes[name]
	if !ok {
		return nil, fmt.Errorf("compute: no recipe named %q", name)
	}
	if len(r.Shell) > 0 && !c.allowShell {
		return nil, fmt.Errorf("compute: recipe %q needs a shell, which is disabled", name)
	}

	values := make(map[string]string, len(args))
	for key, raw := range args {
		spec, ok := r.Inputs[key]
		if !ok {
			return nil, fmt.Errorf("compute: recipe %q has no input %q", name, key)
		}
		v, err := c.checkInput(spec, raw)
		if err != nil {
			return nil, fmt.Errorf("compute: %s: %w", key, err)
		}
		values[key] = v
	}
	for key, spec := range r.Inputs {
		if _, ok := values[key]; !ok && !spec.Optional {
			return nil, fmt.Errorf("compute: %s is required", key)
		}
	}

	argv := make([]string, 0, len(r.Argv)+len(r.Shell))
	if len(r.Shell) > 0 {
		argv = append(argv, r.Shell...)
	}
	for _, a := range r.Argv {
		v, err := substitute(a, values)
		if err != nil {
			return nil, err
		}
		argv = append(argv, v)
	}
	artifacts := make([]string, 0, len(r.Artifacts))
	for _, a := range r.Artifacts {
		v, err := substitute(a, values)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, v)
	}

	dir, err := os.MkdirTemp("", "perekat-compute-")
	if err != nil {
		return nil, err
	}
	return &Job{Recipe: name, Argv: argv, Dir: dir, Workspace: c.workspace, Limits: r.Limits, Network: r.Network, Artifacts: artifacts}, nil
}

// checkInput validates one raw argument and returns its canonical value.
func (c *Catalog) checkInput(spec Input, raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("value contains NUL")
	}
	switch spec.Kind {
	case InputFile, InputPath:
		return c.checkPath(raw)
	case InputDuration:
		if !durationPattern.MatchString(raw) {
			return "", fmt.Errorf("%q is not a duration like 10s or 500ms", raw)
		}
		return raw, nil
	case InputText:
		max := spec.MaxLen
		if max <= 0 {
			max = 4096
		}
		if len(raw) > max {
			return "", fmt.Errorf("text is longer than %d bytes", max)
		}
		return raw, nil
	case InputInt:
		if _, err := strconv.ParseInt(raw, 10, 64); err != nil {
			return "", fmt.Errorf("%q is not an integer", raw)
		}
		return raw, nil
	case InputEnum:
		for _, v := range spec.Values {
			if v == raw {
				return raw, nil
			}
		}
		return "", fmt.Errorf("%q is not one of %v", raw, spec.Values)
	default:
		return "", fmt.Errorf("unknown input kind %q", spec.Kind)
	}
}

// checkPath resolves a file or folder argument and keeps it in the workspace.
func (c *Catalog) checkPath(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty path")
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("path %q is not absolute", raw)
	}
	clean := filepath.Clean(raw)
	resolved, err := resolveExisting(clean)
	if err != nil {
		return "", err
	}
	if !contained(c.workspace, resolved) {
		return "", fmt.Errorf("path %q is outside the compute workspace", raw)
	}
	return resolved, nil
}

// resolveExisting evaluates the longest existing prefix of p.
func resolveExisting(p string) (string, error) {
	rest := ""
	cur := p
	for {
		if _, err := os.Lstat(cur); err == nil {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			if rest == "" {
				return real, nil
			}
			return filepath.Join(real, rest), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Join(cur, rest), nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func contained(root, p string) bool {
	rootReal := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		rootReal = r
	}
	rel, err := filepath.Rel(rootReal, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// placeholders lists the {name} references of a template.
func placeholders(t string) []string {
	var out []string
	for {
		i := strings.IndexByte(t, '{')
		if i < 0 {
			return out
		}
		t = t[i+1:]
		j := strings.IndexByte(t, '}')
		if j < 0 {
			return out
		}
		out = append(out, t[:j])
		t = t[j+1:]
	}
}

// substitute replaces {name} references and rejects any that is left.
func substitute(t string, values map[string]string) (string, error) {
	var b strings.Builder
	for {
		i := strings.IndexByte(t, '{')
		if i < 0 {
			b.WriteString(t)
			break
		}
		j := strings.IndexByte(t[i:], '}')
		if j < 0 {
			b.WriteString(t)
			break
		}
		name := t[i+1 : i+j]
		v, ok := values[name]
		if !ok {
			return "", fmt.Errorf("compute: no value for {%s}", name)
		}
		b.WriteString(t[:i])
		b.WriteString(v)
		t = t[i+j+1:]
	}
	return b.String(), nil
}
